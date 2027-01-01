package guest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
)

func TestProofPublishesOnlyEphemeralIdentity(t *testing.T) {
	id, cert, err := New("aaaaaaaa-2222-3333-4444-555555555555")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "runtime", "identity.json")
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.RequestURI != bootstrap.Endpoint || r.ContentLength != 0 || !id.Key.Equal(r.TLS.PeerCertificates[0].PublicKey) {
			t.Error("wrong proof")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Error(err)
		}
		got, err := bootstrap.Parse(raw, id.UUID)
		if err != nil || !id.Key.Equal(got.Key) {
			t.Error("invalid guest file", err)
		}
		if _, err := bootstrap.Parse(append(raw, ' '), id.UUID); err == nil {
			t.Error("trailing data accepted")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	s.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13}
	s.StartTLS()
	defer s.Close()
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := prove(ctx, "http://example.org", roots, id, cert, path); err == nil {
		t.Fatal("plaintext accepted")
	}
	if err := prove(ctx, s.URL, x509.NewCertPool(), id, cert, path); err == nil || ctx.Err() != nil {
		t.Fatal("untrusted CA did not fail promptly")
	}
	if err := prove(ctx, s.URL, roots, id, cert, path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("identity still published")
	}
	if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := prove(ctx, s.URL, roots, id, cert, path); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwrote existing identity", err)
	}
}
