package admin

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/json"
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
	if got := request("POST", "/api/login", "https://foreign.test", credentials, nil).Code; got != 403 {
		t.Fatalf("cross-origin sign-in accepted: %d", got)
	}
	login := request("POST", "/api/login", origin, credentials, nil)
	if login.Code != 200 || len(login.Result().Cookies()) != 1 {
		t.Fatalf("unexpected sign-in response: %d", login.Code)
	}
	cookie := login.Result().Cookies()[0]
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("management cookie lacks security attributes")
	}
	for _, path := range []string{"/", "/jobs", "/assignments", "/admin", "/admin/appearance", "/admin/hosts", "/runners", "/admin/github", "/admin/audit", "/admin/limits"} {
		if result := request("GET", path, "", nil, nil); result.Code != 303 || result.Header().Get("Location") != "/login" {
			t.Errorf("anonymous access to %s: %d", path, result.Code)
		}
		result := request("GET", path, "", nil, cookie)
		if result.Code != 200 || !strings.Contains(result.Body.String(), `<div id="app"></div>`) || strings.Contains(result.Body.String(), "example-alpha") {
			t.Errorf("missing static SPA entry point for %s", path)
		}
		api := "/api" + path
		if path == "/" {
			api = "/api/overview"
		}
		if got := request("GET", api, "", nil, nil); got.Code != 401 {
			t.Errorf("anonymous data response for %s: %d", path, got.Code)
		}
		data := request("GET", api, "", nil, cookie)
		if data.Code != 200 || !json.Valid(data.Body.Bytes()) || strings.Contains(data.Body.String(), "/admin/configuration") {
			t.Errorf("unexpected API response for %s: %s", path, data.Body)
		}
	}
	if old := request("GET", "/admin/scheduling", "", nil, cookie); old.Code != 303 || old.Header().Get("Location") != "/" {
		t.Fatal("old scheduling bookmarks should lead to Overview")
	}
	page := request("GET", "/api/admin", "", nil, cookie)
	var settingsPage managementPage
	if err := json.Unmarshal(page.Body.Bytes(), &settingsPage); err != nil || settingsPage.CSRF == "" || len(settingsPage.Links) != 3 || !strings.Contains(page.Body.String(), "example-alpha") || !strings.Contains(page.Body.String(), "ControllerBuild") {
		t.Fatalf("missing private settings: %d", page.Code)
	}
	if got := request("POST", "/api/admin", origin, url.Values{"action": {"pause"}}, cookie).Code; got != 403 {
		t.Fatalf("missing write token accepted: %d", got)
	}
	form := url.Values{"action": {"pause"}, "csrf": {settingsPage.CSRF}}
	if got := request("POST", "/api/admin", "https://foreign.test", form, cookie).Code; got != 403 {
		t.Fatalf("cross-origin write accepted: %d", got)
	}
	if result := request("POST", "/api/admin", origin, form, cookie); result.Code != 200 || strings.TrimSpace(result.Body.String()) != `{"Paused":true}` {
		t.Fatalf("pause failed: %d %s", result.Code, result.Body)
	}
	exclude := url.Values{"action": {"repository"}, "csrf": {settingsPage.CSRF}, "target": {"10"}, "repo": {"20"}, "value": {"false"}}
	if result := request("POST", "/api/admin", origin, exclude, cookie); result.Code != 200 || !strings.Contains(result.Body.String(), "/admin/github?notice=saved") {
		t.Fatalf("repository selection failed: %d", result.Code)
	}
	if result := request("GET", "/api/admin/github?notice=saved", "", nil, cookie); !strings.Contains(result.Body.String(), `"Notice":"Settings saved"`) {
		t.Fatal("saved change did not return a success notification")
	}
	invalid := url.Values{"action": {"repository"}, "csrf": {settingsPage.CSRF}, "target": {"10"}, "repo": {"0"}, "value": {"false"}}
	if result := request("POST", "/api/admin", origin, invalid, cookie); result.Code != 400 || !strings.Contains(result.Body.String(), `"Notice":"This repository is not configured for this GitHub App connection."`) {
		t.Fatal("rejected change did not return an error notification")
	}
	invite := url.Values{"action": {"invite"}, "target": {"linux-01"}, "csrf": {settingsPage.CSRF}}
	invited := request("POST", "/api/admin", origin, invite, cookie)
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
	if settingsPage.HostTimeoutSeconds != 15 || settingsPage.RunnerTimeoutSeconds != 15 {
		t.Fatal("expected 15-second default timeouts")
	}
	timeouts := url.Values{"action": {"timeouts"}, "csrf": {settingsPage.CSRF},
		"host_timeout_seconds": {"5"}, "runner_timeout_seconds": {"3600"}}
	if result := request("POST", "/api/admin", origin, timeouts, cookie); result.Code != 200 || !strings.Contains(result.Body.String(), "/admin?notice=saved") {
		t.Fatalf("save timeouts: %d %s", result.Code, result.Body)
	}
	for _, invalid := range [][2]string{{"4", "10"}, {"10", "3601"}, {"", "10"}, {"10", "5.5"}} {
		timeouts.Set("host_timeout_seconds", invalid[0])
		timeouts.Set("runner_timeout_seconds", invalid[1])
		if got := request("POST", "/api/admin", origin, timeouts, cookie).Code; got != 400 {
			t.Errorf("timeout values %v returned %d", invalid, got)
		}
	}
	saved := request("GET", "/api/admin", "", nil, cookie)
	var updated managementPage
	if err := json.Unmarshal(saved.Body.Bytes(), &updated); err != nil ||
		updated.HostTimeoutSeconds != 5 || updated.RunnerTimeoutSeconds != 3600 || !updated.Paused {
		t.Fatalf("unexpected settings after saving timeouts: %s", saved.Body)
	}
	history, err = store.History(ctx, 10)
	if err != nil || len(history) != 6 || history[0].Action != "timeouts" || history[0].Detail != "Host 5 s, Runner 3600 s" {
		t.Fatalf("unexpected timeout audit: %+v, %v", history, err)
	}
	if response := request("GET", "/api/events?view=/jobs", "", nil, nil); response.Code != 401 {
		t.Fatal("anonymous stream accepted")
	}
	done := make(chan struct{})
	close(done)
	server.Done = done
	observer.SetOperator(store)
	observer.SetAssignmentView(func(context.Context) ([]github.AssignmentView, error) { return nil, nil })
	observer.SetPlacementView(func(context.Context) (map[github.JobKey]github.Placement, error) { return nil, nil })
	stream := request("GET", "/api/events?view=/jobs&status=Queued", "", nil, cookie)
	if !stream.Flushed || stream.Header().Get("Content-Type") != "text/event-stream" || !strings.Contains(stream.Body.String(), `"Status":"Queued"`) {
		t.Fatalf("unexpected event stream: %s", stream.Body)
	}
	if !strings.Contains(stream.Body.String(), `"Pilot":true`) || !strings.Contains(stream.Body.String(), `"Paused":true`) {
		t.Fatalf("missing scheduling state in job stream: %s", stream.Body)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `INSERT INTO hosts(name,deadline,serial,revoked) VALUES
		('linux-02',0,'123',0), ('linux-03',0,'456',1)`); err != nil {
		t.Fatal(err)
	}
	if old := request("GET", "/admin/agents", "", nil, cookie); old.Code != 303 || old.Header().Get("Location") != "/admin/hosts" {
		t.Fatal("old agent bookmarks should lead to Hosts")
	}
	if _, err := db.ExecContext(ctx, `UPDATE hosts SET last_seen=unixepoch(),report=? WHERE name='linux-02'`,
		`{"version":2,"resources":{"os":"linux","cpus":4,"parallel":3},"statuses":[{"id":"rr-1","phase":"running","profile":"general"},{"id":"rr-2","phase":"cleaned"}]}`); err != nil {
		t.Fatal(err)
	}
	stream = request("GET", "/api/events?view=/runners", "", nil, cookie)
	if !stream.Flushed || !strings.Contains(stream.Body.String(), `"Host":"linux-02"`) ||
		!strings.Contains(stream.Body.String(), `"RunnerOnline":true`) || strings.Contains(stream.Body.String(), "rr-2") {
		t.Fatalf("unexpected runner stream: %s", stream.Body)
	}
	server.Relay = host.NewController(hosts, nil)
	lookups := 0
	server.AgentRelease = func(_ context.Context, platform string) (host.AgentUpdate, error) {
		lookups++
		if platform != "linux-amd64" {
			t.Fatalf("unexpected platform: %s", platform)
		}
		return host.AgentUpdate{Tag: "v1.2.3", Digest: "sha256:" + strings.Repeat("a", 64)}, nil
	}
	change := func(action string, want int) {
		t.Helper()
		data := url.Values{"action": {action}, "target": {"linux-02"}, "csrf": {settingsPage.CSRF}}
		res := request("POST", "/api/admin", origin, data, cookie)
		if res.Code != want {
			t.Fatalf("%s: %d %s", action, res.Code, res.Body)
		}
	}
	change("drain", 200)
	change("update agent", 400)  // legacy agent
	change("upgrade agent", 400) // file-based controller
	server.Managed = true
	server.AgentUpgrade = func(w http.ResponseWriter, r *http.Request) error {
		if r.PostForm.Get("target") != "linux-02" {
			t.Fatal("wrong upgrade target")
		}
		_, err := io.WriteString(w, `{"InstallCommand":"upgrade"}`)
		return err
	}
	if _, err := db.ExecContext(ctx, `UPDATE hosts SET csr=?,last_seen=unixepoch(),report=? WHERE name='linux-02'`,
		[]byte("key"), `{"version":2,"resources":{"os":"linux","arch":"amd64"}}`); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(request("GET", "/api/admin/hosts", "", nil, cookie).Body.String(), `"CanUpgradeAgent":true`) {
		t.Fatal("missing upgrade action for a managed legacy host")
	}
	data := url.Values{"action": {"upgrade agent"}, "target": {"linux-02"}}
	if got := request("POST", "/api/admin", origin, data, cookie); got.Code != 403 {
		t.Fatal("upgrade command did not require a CSRF token")
	}
	data.Set("csrf", settingsPage.CSRF)
	if got := request("POST", "/api/admin", origin, data, cookie); got.Body.String() != `{"InstallCommand":"upgrade"}` {
		t.Fatalf("unexpected upgrade command response: %s", got.Body)
	}
	server.Managed = false
	report := func(age int, statuses string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `UPDATE hosts SET last_seen=unixepoch()-?,report=? WHERE name='linux-02'`,
			age, `{"version":2,"resources":{"os":"linux","arch":"amd64","cpus":4},"inventory":{"update":{}},"statuses":`+statuses+`}`); err != nil {
			t.Fatal(err)
		}
	}
	change("accept jobs", 200)
	report(0, `[{"id":"job","phase":"prepared"}]`)
	change("update agent", 400)
	report(7200, "[]")
	change("update agent", 400)
	report(0, "[]")
	change("resume", 200)
	change("update agent", 400)
	change("pause", 200)
	change("update agent", 200)
	snapshot, err = store.Read(ctx)
	if err != nil || !snapshot.StartsPaused || snapshot.DrainingHosts["linux-02"] {
		t.Fatalf("global pause should suffice without draining the host: %+v, %v", snapshot, err)
	}
	change("update agent", 400)
	change("accept jobs", 400)
	if lookups != 1 || !strings.Contains(request("GET", "/api/admin/hosts", "", nil, cookie).Body.String(), host.UpdatePending) {
		t.Fatalf("expected one queued agent update, got %d release lookups", lookups)
	}
	// A fresh relay has no pending update. A host drain alone is still sufficient.
	server.Relay = host.NewController(hosts, nil)
	change("resume", 200)
	change("drain", 200)
	change("update agent", 200)
	change("accept jobs", 400)
	if got := request("POST", "/api/logout", origin, form, cookie).Code; got != 200 {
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

func TestStaticEntryAndAssets(t *testing.T) {
	server, err := New(Options{Authenticate: func(string, string) bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	get := func(path string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest("GET", "http://localhost"+path, nil))
		return res
	}
	index := get("/login")
	if index.Code != 200 || !strings.Contains(index.Body.String(), `<div id="app"></div>`) || strings.Contains(index.Body.String(), "<form") {
		t.Fatalf("login must serve the static SPA: %s", index.Body)
	}
	if !strings.Contains(index.Header().Get("Content-Security-Policy"), "connect-src 'self'") {
		t.Fatal("same-origin API requests must be permitted")
	}
	assets := regexp.MustCompile(`/static/[^"]+\.(js|css)`).FindAllString(index.Body.String(), -1)
	if len(assets) < 2 {
		t.Fatal("missing bundled JavaScript or stylesheet")
	}
	for _, asset := range append(assets, "/assets/mark.svg", "/assets/cluster.svg", "/assets/runrs-runr-github-app.png") {
		if res := get(asset); res.Code != 200 || res.Body.Len() == 0 {
			t.Errorf("missing asset %s", asset)
		}
	}
}
