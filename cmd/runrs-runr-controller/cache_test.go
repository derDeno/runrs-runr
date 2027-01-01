package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	api "github.com/derDeno/runrs-runr/internal/cacheapi"
)

func TestCacheSettingsBackupAndOverrides(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(setupSchema + "; INSERT INTO managed_config VALUES(1,'{}')"); err != nil {
		t.Fatal(err)
	}
	cfg := defaultConfig()
	cfg.Hosts["one"] = managedHost{Platform: "linux-amd64"}
	cfg.Hosts["two"] = managedHost{Platform: "linux-arm64"}
	m := &managedServer{config: cfg, db: db}
	if cfg.cacheFor("one") != "" {
		t.Fatal("enabled by default")
	}
	r := httptest.NewRequest("POST", "/api/admin/cache", nil)
	r.PostForm = url.Values{"revision": {"0"}, "action": {"settings"}, "preferred": {"on"}, "origin": {"https://user:pass@cache"}, "mode.two": {"off"}}
	if m.cacheAction(r, &cacheView{}) == nil {
		t.Fatal("accepted credentials")
	}
	r.PostForm.Set("origin", "https://cache:8443")
	if err = m.cacheAction(r, &cacheView{}); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err = db.QueryRow("SELECT body FROM managed_config").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	saved, err := loadManagedConfig(raw)
	if err != nil || saved.cacheFor("one") != "https://cache:8443" || saved.cacheFor("two") != "" {
		t.Fatal(err)
	}
	if m.cacheAction(r, &cacheView{}) == nil {
		t.Fatal("accepted stale settings")
	}
}
func TestCacheVersionGateAndCredentialIsolation(t *testing.T) {
	token := strings.Repeat("x", 32)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.Method != "GET" || r.URL.Path != "/v1/status" {
			t.Error("unexpected request")
		}
		json.NewEncoder(w).Encode(api.Status{API: api.Version + 1})
	}))
	defer srv.Close()
	t.Setenv("RUNRS_CACHE_ADMIN", srv.URL)
	t.Setenv("RUNRS_CACHE_TOKEN", token)
	old := cacheClient
	cacheClient = srv.Client()
	defer func() { cacheClient = old }()
	m := &managedServer{config: defaultConfig()}
	for _, method := range []string{"GET", "POST"} {
		r := httptest.NewRequest(method, "/api/admin/cache", nil)
		r.PostForm = url.Values{"action": {"delete"}, "id": {strings.Repeat("a", 64)}}
		w := httptest.NewRecorder()
		m.configure(w, r)
		if strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), srv.URL) {
			t.Fatal("exposed credentials")
		}
		if method == "POST" && w.Code != 400 {
			t.Fatal("write allowed")
		}
		if method == "GET" {
			var view cacheView
			if json.Unmarshal(w.Body.Bytes(), &view) != nil || !view.Available || view.Compatible {
				t.Fatal(w.Body.String())
			}
		}
	}
}

func TestSourceSelectionRequiresMatchingService(t *testing.T) {
	for _, source := range []string{"", "playwright", "npm"} {
		t.Run("response-"+source, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(api.SourceHeader) != "npm" {
					t.Errorf("missing source selector")
				}
				switch r.URL.Path {
				case "/v1/status":
					json.NewEncoder(w).Encode(api.Status{API: api.Version, Source: source})
				case "/v1/objects":
					if source != "npm" {
						t.Error("wrong source read")
					}
					json.NewEncoder(w).Encode(api.List{})
				default:
					t.Error(r.URL.Path)
				}
			}))
			defer srv.Close()
			t.Setenv("RUNRS_CACHE_ADMIN", srv.URL)
			t.Setenv("RUNRS_CACHE_TOKEN", strings.Repeat("x", 32))
			old := cacheClient
			cacheClient = srv.Client()
			defer func() { cacheClient = old }()
			m := &managedServer{config: defaultConfig()}
			m.config.CachePins = map[string]string{api.Key("archive.zip"): "archive.zip", api.SourceKey("npm", "is-number"): "is-number"}
			w := httptest.NewRecorder()
			m.cachePage(w, httptest.NewRequest("GET", "/api/admin/cache?source=npm", nil))
			var v cacheView
			if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Compatible != (source == "npm") || len(v.Pins) != 1 || v.Source != "npm" {
				t.Fatal(w.Body.String())
			}
		})
	}
}

func TestScopedPurgeKeepsUnrelatedPinRequests(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(setupSchema + "; INSERT INTO managed_config VALUES(1,'{}')"); err != nil {
		t.Fatal(err)
	}
	cfg := defaultConfig()
	one, two := api.SourceKey("npm", "one"), api.SourceKey("npm", "two")
	cfg.CachePins = map[string]string{one: "one", two: "two", api.Key("one"): "one"}
	m := &managedServer{config: cfg, db: db}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.Request
		if r.URL.Path != "/v1/purge" || r.Header.Get(api.SourceHeader) != "npm" || json.NewDecoder(r.Body).Decode(&req) != nil ||
			req.Package != "one" || req.AllSources || !req.IncludePins || req.Preview != "checked" {
			t.Error("wrong cleanup scope")
		}
		json.NewEncoder(w).Encode(api.Result{Count: 1, RemovedPins: []string{one}})
	}))
	defer srv.Close()
	t.Setenv("RUNRS_CACHE_ADMIN", srv.URL)
	t.Setenv("RUNRS_CACHE_TOKEN", strings.Repeat("x", 32))
	old := cacheClient
	cacheClient = srv.Client()
	defer func() { cacheClient = old }()
	v := &cacheView{Source: "npm", Compatible: true}
	r := httptest.NewRequest("POST", "/api/admin/cache?source=npm", nil)
	r.PostForm = url.Values{"action": {"purge"}, "preview": {"checked"}, "include": {"on"}, "revision": {"0"}, "purgePackage": {"one"}}
	if m.cacheAction(r, v) == nil {
		t.Fatal("old service accepted package scope")
	}
	v.Status.ScopedPurge = true
	for _, name := range []string{"", "  "} {
		r.PostForm.Set("purgePackage", name)
		if m.cacheAction(r, v) == nil {
			t.Fatal("empty package expanded to whole source")
		}
	}
	r.PostForm.Set("purgePackage", "one")
	if err := m.cacheAction(r, v); err != nil {
		t.Fatal(err)
	}
	if len(m.config.CachePins) != 2 || m.config.CachePins[two] != "two" || m.config.CachePins[api.Key("one")] != "one" {
		t.Fatal(m.config.CachePins)
	}
}
