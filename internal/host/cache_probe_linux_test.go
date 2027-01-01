package host

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCacheProbe(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	if cacheAvailable(context.Background(), server.URL) {
		t.Fatal("accepted untrusted certificate")
	}
	old := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = old }()
	if !cacheAvailable(context.Background(), server.URL) {
		t.Fatal("trusted cache unavailable")
	}
	for _, raw := range []string{"http://cache", "https://user@cache", "https://host/path", "https://cache?x=1", "https://cache#secret"} {
		if ValidCacheOrigin(raw) {
			t.Fatal(raw)
		}
	}
}
