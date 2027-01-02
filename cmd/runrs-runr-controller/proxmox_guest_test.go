package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/bootstrap/guest"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
)

func checkBinding(t *testing.T, dir string, b host.GuestBinding, want bool) {
	t.Helper()
	r, err := host.OpenRegistry(t.Context(), filepath.Join(dir, "hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	active, err := r.GuestActive(t.Context(), b)
	if err != nil || active != want {
		t.Fatalf("guest active %v, want %v: %v", active, want, err)
	}
}

func testIdentification(t *testing.T, dir string, cfg pveConfig, p proxmox.Preview, s *httptest.Server, id bootstrap.Identity, cert tls.Certificate, set func(string)) host.GuestBinding {
	key, err := x509.MarshalPKCS8PrivateKey(s.TLS.Certificates[0].PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	_, wrong, err := guest.New(id.UUID)
	if err != nil {
		t.Fatal(err)
	}
	var binding host.GuestBinding
	for _, mode := range []string{"denied", "unrestricted", "wrong uuid", "truncated", "changed key", "valid", "replay"} {
		set(mode)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Bootstrap = bootstrapConfig{Listen: ln.Addr().String(), CertFile: "ca", KeyFile: "key"}
		ln.Close()
		body, _ := json.Marshal(cfg)
		path := filepath.Join(dir, "config")
		if err = os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		var out bytes.Buffer
		done := make(chan error, 1)
		go func() { done <- runProxmox(ctx, "identify", path, dir, p.Approval(), &out) }()
		if mode == "changed key" || mode == "valid" || mode == "replay" {
			for _, credential := range []tls.Certificate{wrong, cert} {
				client := http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{credential}}}}
				for {
					req, _ := http.NewRequestWithContext(ctx, "POST", "https://"+cfg.Bootstrap.Listen+bootstrap.Endpoint, nil)
					resp, err := client.Do(req)
					if err != nil {
						if ctx.Err() != nil {
							t.Fatalf("%s: %v", mode, err)
						}
						var op *net.OpError
						if errors.As(err, &op) && op.Op == "dial" {
							time.Sleep(10 * time.Millisecond)
							continue
						}
						if !bytes.Equal(credential.Certificate[0], wrong.Certificate[0]) {
							t.Fatal(err)
						}
						break
					}
					resp.Body.Close()
					if bytes.Equal(credential.Certificate[0], wrong.Certificate[0]) || (resp.StatusCode == 204) != (mode == "valid") {
						t.Fatalf("%s: unexpected response %d", mode, resp.StatusCode)
					}
					break
				}
			}
		}
		err = <-done
		cancel()
		if (err == nil) != (mode == "valid") || err == context.DeadlineExceeded {
			t.Fatalf("%s: %v", mode, err)
		}
		if mode == "valid" {
			if json.Unmarshal(out.Bytes(), &binding) != nil || binding.Fingerprint != id.Fingerprint() || binding.Generation != 1 || binding.PlanID != p.Approval() || binding.UUID != id.UUID {
				t.Fatal(out.String())
			}
		}
	}
	return binding
}

func TestGuestListenerRoutesByVerifiedIdentity(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	var listener guestListener
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var ids []bootstrap.Identity
	var certs []tls.Certificate
	for _, uuid := range []string{"11111111-1234-1234-1234-123456789012", "22222222-1234-1234-1234-123456789012", "33333333-1234-1234-1234-123456789012"} {
		id, cert, err := guest.New(uuid)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		certs = append(certs, cert)
	}
	done := make(chan error, 2)
	for _, id := range ids[:2] {
		go func() {
			conn, err := listener.accept(ctx, "127.0.0.1:0", server.TLS.Certificates[0], id)
			if err == nil {
				defer conn.Close()
				if conn.ConnectionState().PeerCertificates[0].Subject.CommonName != id.UUID {
					err = bootstrap.ErrIdentity
				}
			}
			done <- err
		}()
	}
	address := ""
	for address == "" && ctx.Err() == nil {
		listener.mu.Lock()
		if len(listener.waiting) == 2 {
			address = listener.ln.Addr().String()
		}
		listener.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	for _, i := range []int{2, 1, 0} {
		protocols := []string{bootstrap.NativeProtocol, bootstrap.RouteProtocol + ids[i].Fingerprint()}
		if i == 1 {
			protocols = append([]string{bootstrap.DiagnosticProtocol}, protocols...)
		}
		conn, err := tls.Dial("tcp", address, &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{certs[i]}, NextProtos: protocols})
		if err == nil && conn.ConnectionState().NegotiatedProtocol != protocols[0] {
			t.Fatal("unexpected guest protocol")
		}
		if (i == 2) != (err != nil) {
			t.Fatalf("guest %d: %v", i, err)
		}
		if conn != nil {
			conn.Close()
		}
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
