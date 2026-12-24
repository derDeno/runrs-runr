package main

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func TestSetupSections(t *testing.T) {
	cfg := defaultConfig()
	cfg.Hosts["linux-01"] = managedHost{Platform: "linux-arm64", Profiles: []string{"linux"}, TrustedDocker: false}
	server := &managedServer{config: cfg}
	for _, test := range []struct{ section, title, field string }{
		{"network", "Netzwerk", `name="agent_origin"`},
		{"github", "GitHub Apps", `name="client_id"`},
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
	}
}
