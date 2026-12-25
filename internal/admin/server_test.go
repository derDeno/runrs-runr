package admin

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
)

func TestManagedAdministrationOnPublishedPort(t *testing.T) {
	const remote = "http://192.0.2.10:5014"
	s := &Server{Options: Options{Managed: true}}
	for _, tt := range []struct {
		method, address, origin string
		want                    bool
	}{
		{http.MethodGet, remote, "", true},
		{http.MethodPost, remote, remote, true},
		{http.MethodPost, remote, "http://192.0.2.10:5015", false},
		{http.MethodPost, remote, "", false},
	} {
		request := httptest.NewRequest(tt.method, tt.address+"/login", nil)
		request.Header.Set("Origin", tt.origin)
		if got := s.validOrigin(request); got != tt.want {
			t.Errorf("%s %s with origin %q: got %t, want %t", tt.method, tt.address, tt.origin, got, tt.want)
		}
	}
	s.Managed = false
	if s.validOrigin(httptest.NewRequest(http.MethodGet, remote+"/login", nil)) {
		t.Fatal("file-based administration without an explicit origin was reachable on a remote host")
	}
}

func TestManagedAdministrationThroughHTTPSTunnel(t *testing.T) {
	const origin = "https://ci.example.net"
	s := &Server{Options: Options{Managed: true}}
	request := httptest.NewRequest(http.MethodPost, "http://ci.example.net/login", nil)
	request.Header.Set("X-Forwarded-Proto", "https")
	request.Header.Set("X-Forwarded-Host", "other.example.net")
	for _, tt := range []struct {
		origin string
		want   bool
	}{
		{origin, true},
		{"http://ci.example.net", false},
		{"https://other.example.net", false},
		{"", false},
	} {
		request.Header.Set("Origin", tt.origin)
		if got := s.validOrigin(request); got != tt.want {
			t.Errorf("origin %q: got %t, want %t", tt.origin, got, tt.want)
		}
	}
	request.Header.Set("Origin", origin)
	if !s.cookie(request, "session", 3600).Secure {
		t.Fatal("HTTPS tunnel session cookie lacks Secure")
	}
	request.Header.Del("X-Forwarded-Proto")
	if s.validOrigin(request) || s.cookie(request, "session", 3600).Secure {
		t.Fatal("direct HTTP used the tunnel's HTTPS origin")
	}
	request.Header.Set("X-Forwarded-Proto", "https")
	s.Origin = "https://admin.example.net"
	if s.validOrigin(request) {
		t.Fatal("tunnel request overrode the configured admin origin")
	}
}

func TestManagedAdministrationLocalFallback(t *testing.T) {
	const domain = "https://ci.example.net"
	const lan = "http://192.168.1.20:8082"
	const v6 = "http://[fd00::20]:8082"
	s := &Server{Options: Options{Managed: true, Origin: domain}}
	for _, tt := range []struct {
		address, origin, peer, proto string
		want                         bool
	}{
		{lan, lan, "192.168.1.42:1234", "", true},
		{v6, v6, "[fd00::42]:1234", "", true},
		{lan, "http://192.168.1.20:8083", "192.168.1.42:1234", "", false},
		{lan, domain, "192.168.1.42:1234", "", false},
		{lan, lan, "198.51.100.10:1234", "", false},
		{lan, lan, "192.168.1.42:1234", "https", false},
		{"http://ci.example.net", domain, "192.168.1.42:1234", "https", true},
	} {
		req := httptest.NewRequest(http.MethodPost, tt.address+"/login", nil)
		req.RemoteAddr = tt.peer
		req.Header.Set("Origin", tt.origin)
		req.Header.Set("X-Forwarded-Proto", tt.proto)
		if got := s.validOrigin(req); got != tt.want {
			t.Errorf("%s with origin %s from %s (forwarded %q): got %t, want %t", tt.address, tt.origin, tt.peer, tt.proto, got, tt.want)
		}
		if tt.want && s.cookie(req, "session", 3600).Secure != (tt.origin == domain) {
			t.Errorf("session cookie has the wrong Secure setting for %s", tt.address)
		}
	}
	s.Managed = false
	req := httptest.NewRequest(http.MethodGet, lan+"/login", nil)
	req.RemoteAddr = "192.168.1.42:1234"
	if s.validOrigin(req) {
		t.Fatal("file-based administration allowed the managed LAN fallback")
	}
}

func TestManagementSessionAndWriteProtection(t *testing.T) {
	dir := t.TempDir()
	settings := loadFixture(t, dir)
	ctx := t.Context()
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	observer, err := github.Open(ctx, filepath.Join(dir, "github.db"), settings, log)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	store, err := control.Open(ctx, filepath.Join(dir, "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	hosts, err := host.OpenRegistry(ctx, filepath.Join(dir, "hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer hosts.Close()
	server, err := New(Options{Origin: "https://operator.test", Observer: observer, Store: store, Hosts: hosts, Logger: log})
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	request := func(method, path, origin string, data url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://operator.test"+path, strings.NewReader(data.Encode()))
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	const origin = "https://operator.test"
	if got := request("GET", "/", "", nil, nil).Code; got != 303 {
		t.Fatalf("anonymous queue response: %d", got)
	}
	credentials := url.Values{"username": {"admin"}, "password": {"fixture-password"}}
	if got := request("POST", "/login", "https://foreign.test", credentials, nil).Code; got != 403 {
		t.Fatalf("cross-origin sign-in accepted: %d", got)
	}
	login := request("POST", "/login", origin, credentials, nil)
	if login.Code != 303 || len(login.Result().Cookies()) != 1 {
		t.Fatalf("unexpected sign-in response: %d", login.Code)
	}
	cookie := login.Result().Cookies()[0]
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("management cookie lacks security attributes")
	}
	for _, path := range []string{"/", "/jobs", "/assignments", "/admin", "/admin/appearance", "/admin/hosts", "/admin/github", "/admin/audit", "/admin/scheduling", "/admin/limits"} {
		if result := request("GET", path, "", nil, nil); result.Code != 303 || result.Header().Get("Location") != "/login" {
			t.Errorf("anonymous access to %s: %d", path, result.Code)
		}
		result := request("GET", path, "", nil, cookie)
		html := result.Body.String()
		if result.Code != 200 || !strings.Contains(html, "</html>") || strings.Count(html, `aria-current="page"`) != 1 || strings.Contains(html, "/admin/configuration") {
			t.Errorf("incomplete or inconsistent navigation for %s: %d", path, result.Code)
		}
	}
	page := request("GET", "/admin", "", nil, cookie)
	token := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(page.Body.String())
	if page.Code != 200 || len(token) != 2 || !strings.Contains(page.Body.String(), "example-alpha") ||
		!strings.Contains(page.Body.String(), "Controller build") {
		t.Fatalf("missing private form or connection: %d", page.Code)
	}
	if got := request("POST", "/admin", origin, url.Values{"action": {"pause"}}, cookie).Code; got != 403 {
		t.Fatalf("missing write token accepted: %d", got)
	}
	form := url.Values{"action": {"pause"}, "csrf": {token[1]}}
	if got := request("POST", "/admin", "https://foreign.test", form, cookie).Code; got != 403 {
		t.Fatalf("cross-origin write accepted: %d", got)
	}
	if got := request("POST", "/admin", origin, form, cookie).Code; got != 303 {
		t.Fatalf("pause failed: %d", got)
	}
	exclude := url.Values{"action": {"repository"}, "csrf": {token[1]}, "target": {"10"}, "repo": {"20"}, "value": {"false"}}
	if result := request("POST", "/admin", origin, exclude, cookie); result.Code != 303 || result.Header().Get("Location") != "/admin/github?notice=saved" {
		t.Fatalf("repository selection failed: %d", result.Code)
	}
	if result := request("GET", "/admin/github?notice=saved", "", nil, cookie); !strings.Contains(result.Body.String(), `data-message role="status">Settings saved`) {
		t.Fatal("saved change did not render a success notification")
	}
	invalid := url.Values{"action": {"repository"}, "csrf": {token[1]}, "target": {"10"}, "repo": {"0"}, "value": {"false"}}
	if result := request("POST", "/admin", origin, invalid, cookie); !strings.Contains(result.Body.String(), `data-message role="alert">repository is outside the configured installation`) {
		t.Fatal("rejected change did not render an error notification")
	}
	invite := url.Values{"action": {"invite"}, "target": {"linux-01"}, "csrf": {token[1]}}
	invited := request("POST", "/admin", origin, invite, cookie)
	if invited.Code != 200 || !strings.Contains(invited.Body.String(), "Enrollment code") {
		t.Fatal("host invitation was not returned to the operator")
	}
	snapshot, err := store.Read(ctx)
	if err != nil || !snapshot.StartsPaused || snapshot.Observes(10, 20) {
		t.Fatalf("operator settings were not persisted: %+v, %v", snapshot, err)
	}
	history, err := store.History(ctx, 10)
	if err != nil || len(history) != 5 || history[2].Action != "repository" || history[2].Actor != "admin" {
		t.Fatalf("unexpected audit log: %+v, %v", history, err)
	}
	if got := request("POST", "/logout", origin, form, cookie).Code; got != 303 {
		t.Fatalf("logout failed: %d", got)
	}
	if got := request("GET", "/admin", "", nil, cookie).Code; got != 303 {
		t.Fatalf("revoked session still in use: %d", got)
	}
}

func loadFixture(t *testing.T, dir string) github.Settings {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string][]byte{
		"password": []byte("fixture-password"), "secret": []byte("fixture-secret"),
		"key.pem": pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}),
		"settings.json": []byte(`{
			"admin_password_file":"password","profiles":{"general":"rr-general"},
			"apps":[{"name":"fixture","client_id":"test","private_key_file":"key.pem","webhook_secret_file":"secret",
			"installations":[{"id":10,"organization":"example-alpha","runner_group_id":1,
			"repositories":[{"id":20,"name":"demo"}]}]}]` + "}"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), value, 0600); err != nil {
			t.Fatal(err)
		}
	}
	settings, err := github.LoadSettings(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

func TestSignInPreferencesAndAssets(t *testing.T) {
	server, err := New(Options{Authenticate: func(string, string) bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	for _, test := range []struct{ lang, theme, heading string }{
		{"", "", "Anmelden"}, {"en", "light", "Sign in"}, {"de", "dark", "Anmelden"}, {"unknown", "unknown", "Anmelden"},
	} {
		req := httptest.NewRequest("GET", "http://localhost/login", nil)
		req.Header.Set("Accept-Language", "de-DE,de;q=0.9")
		req.AddCookie(&http.Cookie{Name: "rr_lang", Value: test.lang})
		req.AddCookie(&http.Cookie{Name: "rr_theme", Value: test.theme})
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		theme := test.theme
		if theme == "" || theme == "unknown" {
			theme = "auto"
		}
		body := recorder.Body.String()
		if !strings.Contains(body, "<h1>"+test.heading+"</h1>") || !strings.Contains(body, `data-theme="`+theme+`"`) || !strings.Contains(body, "/assets/mark.svg") {
			t.Errorf("preferences not applied: %+v", test)
		}
	}
	for _, asset := range []string{"ui.css", "ui.js", "mark.svg", "cluster.svg", "runrs-runr-github-app.png"} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest("GET", "http://localhost/assets/"+asset, nil))
		if res.Code != 200 || res.Body.Len() == 0 {
			t.Errorf("missing asset %s", asset)
		}
	}
}
