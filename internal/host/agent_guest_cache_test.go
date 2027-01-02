package host

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestGuestCachePolicy(t *testing.T) {
	for _, test := range []struct {
		status   int
		result   string
		fallback bool
	}{
		{503, GuestDisabled, true}, {502, GuestDisabled, true}, {403, GuestDenied, false}, {401, GuestDenied, false}, {302, GuestInvalid, false}, {404, GuestInvalid, false}, {500, GuestInvalid, false},
	} {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/playwright/-/healthz" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Error("unexpected request")
			}
			w.Header().Set("Location", "/other")
			w.WriteHeader(test.status)
		}))
		p := GuestCachePolicy{"preferred", srv.URL}
		result, env := guestCacheCheck(t.Context(), p, t.TempDir(), srv.Client().Transport, "")
		srv.Close()
		if result != test.result || env != nil || p.Allows(result) != test.fallback {
			t.Fatal(test, result, env)
		}
		p.Mode = "required"
		if p.Allows(result) {
			t.Fatal("required policy bypassed")
		}
		result, _ = probeGuestCache(t.Context(), p, "")
		if result != GuestUnavailable {
			t.Fatal(result)
		}
	}
	for _, raw := range []string{"https://user:token@server", "https://mirror/path", "http://host", "https://host?key=value"} {
		if (GuestCachePolicy{"preferred", raw}).Valid() {
			t.Fatal("invalid origin")
		}
	}
}

func TestGuestCacheNodeTrust(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/playwright/-/healthz" || r.Method != "GET" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected request")
		}
	}))
	defer srv.Close()
	p := GuestCachePolicy{"preferred", srv.URL}
	if result, env := probeGuestCache(t.Context(), p, ""); result != GuestTLS || env != nil || p.Allows(result) {
		t.Fatal(result, env)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js unavailable")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "externals", "node24", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(node, filepath.Join(bin, "node")); err != nil {
		t.Fatal(err)
	}
	// The Go probe trusts the fixture. The tool must independently verify it.
	if result, env := guestCacheCheck(t.Context(), p, dir, srv.Client().Transport, ""); result != GuestTool || env != nil || p.Allows(result) {
		t.Fatal(result, env)
	}
	ca := filepath.Join(dir, "roots.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	result, env := guestCacheCheck(t.Context(), p, dir, srv.Client().Transport, ca)
	if result != GuestMirror || !p.Allows(result) || !slices.Equal(env, []string{"NODE_EXTRA_CA_CERTS=" + ca, "PLAYWRIGHT_DOWNLOAD_HOST=" + srv.URL + "/playwright"}) {
		t.Fatal(result, env)
	}
}
