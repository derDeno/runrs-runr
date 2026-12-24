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
	if got := request("POST", "/admin", origin, exclude, cookie).Code; got != 303 {
		t.Fatalf("repository selection failed: %d", got)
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
