package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
)

func TestBootstrapWindowAndOrigin(t *testing.T) {
	server := &managedServer{deadline: time.Now().Add(setupWindow)}
	const publishedAddress = "http://192.0.2.10:5014"
	request := func(method, address, origin, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, address, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", origin)
		server.bootstrap(w, r)
		return w
	}
	setup := request("GET", publishedAddress+"/setup", "", "")
	if setup.Code != http.StatusOK ||
		!strings.Contains(setup.Body.String(), `minlength="6"`) || strings.Contains(setup.Body.String(), `name="code"`) {
		t.Fatalf("unexpected setup response: %d %s", setup.Code, setup.Body)
	}
	if policy := setup.Header().Get("Referrer-Policy"); policy != "same-origin" {
		t.Fatalf("setup forms need a same-origin referrer policy, got %q", policy)
	}
	const password = "password=secret&confirmation=secret"
	for _, origin := range []string{"http://example.test", "http://192.0.2.10:5015", "null", ""} {
		if w := request("POST", publishedAddress+"/setup", origin, password); w.Code != http.StatusForbidden {
			t.Fatalf("POST with origin %q returned %d", origin, w.Code)
		}
	}
	for _, body := range []string{
		"password=short&confirmation=short",
		"password=secret&confirmation=wrong",
		"password=%C3%A4%C3%A4%C3%A4%C3%A4%C3%A4&confirmation=%C3%A4%C3%A4%C3%A4%C3%A4%C3%A4",
	} {
		if w := request("POST", publishedAddress+"/setup", publishedAddress, body); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid password submission returned %d", w.Code)
		}
	}
	server.deadline = time.Now().Add(-time.Second)
	for _, method := range []string{"GET", "POST"} {
		if w := request(method, publishedAddress+"/setup", publishedAddress, password); w.Code != http.StatusGone {
			t.Fatalf("expired setup %s returned %d", method, w.Code)
		}
	}
}

func TestSharedPortUsesTLSForAgents(t *testing.T) {
	cert, key, err := host.CreateAuthority()
	if err != nil {
		t.Fatal(err)
	}
	ca, err := host.ManagedAuthority(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsListener := sharePort(listener, ca.ServerTLS("127.0.0.1"))
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			io.WriteString(w, "agent")
			return
		}
		io.WriteString(w, "web")
	})}
	go server.Serve(tlsListener)
	t.Cleanup(func() { _ = server.Close() })
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(cert) {
		t.Fatal("generated CA could not be loaded")
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13},
	}}
	for _, tt := range []struct{ scheme, body string }{{"http", "web"}, {"https", "agent"}} {
		response, err := client.Get(tt.scheme + "://" + listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || string(body) != tt.body {
			t.Fatalf("%s: returned %q, err=%v", tt.scheme, body, err)
		}
	}
}

func TestPublicHTTPSRoutesWebTraffic(t *testing.T) {
	const hostname = "ci.example.net"
	server := &managedServer{data: t.TempDir()}
	public := server.publicHTTPSEndpoint()
	hello := &tls.ClientHelloInfo{ServerName: hostname}
	if _, err := public.tls.GetConfigForClient(hello); err == nil {
		t.Fatal("public TLS accepted a connection before setup")
	}

	handler := func(body string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, body)
		})
	}
	server.active.Store(&managedRuntime{
		runtime:      runtime{admin: handler("admin"), webhooks: handler("webhook")},
		agents:       handler("agent"),
		publicOrigin: &url.URL{Scheme: "https", Host: hostname},
	})
	if _, err := public.tls.GetConfigForClient(hello); err != nil {
		t.Fatal(err)
	}
	if _, err := public.tls.GetConfigForClient(&tls.ClientHelloInfo{ServerName: "other.example.net"}); err == nil {
		t.Fatal("public TLS accepted an unrelated hostname")
	}

	for _, tt := range []struct {
		handler http.Handler
		url     string
		status  int
		body    string
	}{
		{public.handler, "https://" + hostname + "/login", http.StatusOK, "admin"},
		{public.handler, "https://" + hostname + "/admin/configuration", http.StatusOK, "admin"},
		{public.handler, "https://" + hostname + "/webhooks/github/check", http.StatusOK, "webhook"},
		{public.handler, "https://other.example.net/login", http.StatusNotFound, "404 page not found\n"},
		{server, "https://" + hostname + "/login", http.StatusOK, "agent"},
	} {
		res := httptest.NewRecorder()
		tt.handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, tt.url, nil))
		if res.Code != tt.status || res.Body.String() != tt.body {
			t.Errorf("%s returned %d %q, want %d %q", tt.url, res.Code, res.Body, tt.status, tt.body)
		}
	}
}

func TestSetupSections(t *testing.T) {
	cfg := defaultConfig()
	cfg.Apps = []managedApp{{ManagedApp: github.ManagedApp{Credentials: github.Credentials{Name: "ci-app"}}, Slug: "ci-app"}}
	cfg.Hosts["linux-01"] = managedHost{Platform: "linux-arm64", Profiles: []string{"linux"}, TrustedDocker: false}
	server := &managedServer{config: cfg}
	for _, test := range []struct{ section, title, field string }{
		{"network", "Netzwerk", `name="controller_origin"`},
		{"github", "GitHub Apps", `value="remove-app"`},
		{"hosts&host=linux-01", "Host-Einrichtung", `value="linux-arm64" selected`},
		{"profiles", "Runner-Profile", `name="ram_mib"`},
		{"verify", "Test-Workflow", "Testjob ausführen"},
	} {
		req := httptest.NewRequest("GET", "/admin/configuration?section="+test.section, nil)
		req.Header.Set("Accept-Language", "de")
		res := httptest.NewRecorder()
		server.configure(res, req)
		body := res.Body.String()
		if res.Code != 200 || !strings.Contains(body, "<h1>"+test.title+"</h1>") || !strings.Contains(body, test.field) || !strings.Contains(body, "</html>") || strings.Count(body, `aria-current="page"`) != 1 {
			t.Errorf("incomplete section %s: %s", test.section, body)
		}
		if test.section != "network" && strings.Contains(body, `name="agent_origin"`) {
			t.Errorf("network form leaked into %s", test.section)
		}
		if test.section == "network" && !strings.Contains(body, `value="shared" selected`) {
			t.Error("new installations should share the controller address")
		}
	}
}

func TestRemoveAppClearsItsInstallationMappings(t *testing.T) {
	cfg := defaultConfig()
	cfg.Apps = []managedApp{
		{ManagedApp: github.ManagedApp{
			Credentials:   github.Credentials{Name: "removed"},
			Installations: []github.Installation{{ID: 1}, {ID: 2}},
		}},
		{ManagedApp: github.ManagedApp{
			Credentials:   github.Credentials{Name: "retained"},
			Installations: []github.Installation{{ID: 3}},
		}},
	}
	cfg.Groups = map[int64]string{1: "group-one", 2: "group-two", 3: "group-three"}
	cfg.Hosts["mac"] = managedHost{Accounts: map[int64]string{1: "ci-one", 3: "ci-three"}}
	cfg.Hosts["linux"] = managedHost{}

	if err := removeApp(&cfg, "removed"); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Apps) != 1 || cfg.Apps[0].Name != "retained" {
		t.Fatalf("unexpected Apps after removal: %v", cfg.Apps)
	}
	if len(cfg.Groups) != 1 || cfg.Groups[3] != "group-three" {
		t.Fatalf("unexpected runner group mappings: %v", cfg.Groups)
	}
	if accounts := cfg.Hosts["mac"].Accounts; len(accounts) != 1 || accounts[3] != "ci-three" {
		t.Fatalf("unexpected macOS account mappings: %v", accounts)
	}
	if err := removeApp(&cfg, "removed"); err == nil {
		t.Fatal("removing an unknown App reported success")
	}
}

func TestNetworkAdminAccess(t *testing.T) {
	const controller = "https://ci.example.net"
	const admin = "https://admin.example.net"
	const agent = "https://192.168.1.20:8082"

	var legacy managedConfig
	if err := json.Unmarshal([]byte(`{"AdminOrigin":"`+admin+`","WebhookOrigin":"`+controller+`"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if got := legacy.adminOrigin(); got != admin {
		t.Fatalf("existing private admin address became %q", got)
	}
	legacy.AdminOrigin = ""
	if got := legacy.adminOrigin(); got != "" {
		t.Fatalf("existing webhook-only address enabled HTTPS admin at %q", got)
	}

	for _, tt := range []struct {
		access, entered, want string
	}{
		{"shared", admin, controller},
		{"direct", admin, ""},
		{"separate", admin, admin},
	} {
		t.Run(tt.access, func(t *testing.T) {
			next := legacy
			r := &http.Request{PostForm: url.Values{
				"controller_origin": {"https://CI.example.net:443/"},
				"agent_origin":      {agent},
				"admin_access":      {tt.access},
				"admin_origin":      {tt.entered},
				"parallel":          {"1"},
			}}
			if err := updateNetwork(r, &next); err != nil {
				t.Fatal(err)
			}
			if next.WebhookOrigin != controller || next.AgentOrigin != agent || next.adminOrigin() != tt.want {
				t.Fatalf("got controller %q, agent %q, admin %q, want %q, %q, %q", next.WebhookOrigin, next.AgentOrigin, next.adminOrigin(), controller, agent, tt.want)
			}
		})
	}
}
