package main

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
)

func revokePilot(ctx context.Context, data string, job pool.PilotClone) error {
	registry, err := host.OpenRegistry(ctx, filepath.Join(data, "hosts.db"))
	if err != nil {
		return err
	}
	defer registry.Close()
	return registry.RevokeGuest(ctx, job.InstanceID, job.Generation)
}

func identifyPilot(ctx context.Context, c *proxmox.Client, p proxmox.Preview, pinned proxmox.Machine, job pool.PilotClone, cfg bootstrapConfig, data string) (host.GuestBinding, error) {
	var binding host.GuestBinding
	cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
	if err != nil || cfg.Listen == "" {
		return binding, errors.New("guest bootstrap requires a listen address and TLS certificate/key pair")
	}
	id, err := c.GuestIdentity(ctx, p, pinned)
	if err != nil {
		return binding, err
	}
	registry, err := host.OpenRegistry(ctx, filepath.Join(data, "hosts.db"))
	if err != nil {
		return binding, err
	}
	defer registry.Close()
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return binding, err
	}
	err = serveGuestProof(ctx, ln, cert, id, func(expiry time.Time) error {
		current, err := c.GuestIdentity(ctx, p, pinned)
		if err != nil {
			return err
		}
		if current.UUID != id.UUID || !id.Key.Equal(current.Key) {
			return bootstrap.ErrIdentity
		}
		binding, err = registry.BindGuest(ctx, job.InstanceID, job.Generation, job.RequestID, id, expiry)
		return err
	})
	return binding, err
}

// TLS CertificateVerify proves possession over a fresh handshake transcript.
// The trust anchor for the guest is the key read through QGA, not a host CA.
func serveGuestProof(ctx context.Context, ln net.Listener, cert tls.Certificate, id bootstrap.Identity, accept func(time.Time) error) error {
	config := guestTLS(cert, id)
	return serveProofHTTP(ctx, ln, config, accept)
}

func guestTLS(cert tls.Certificate, id bootstrap.Identity) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13,
		ClientAuth: tls.RequireAnyClientCert, SessionTicketsDisabled: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			if s.DidResume || len(s.PeerCertificates) != 1 {
				return bootstrap.ErrIdentity
			}
			leaf := s.PeerCertificates[0]
			key, ok := leaf.PublicKey.(ed25519.PublicKey)
			now := time.Now()
			if !ok || !id.Key.Equal(key) || leaf.Subject.CommonName != id.UUID || now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) || leaf.NotAfter.Sub(leaf.NotBefore) > 6*time.Minute {
				return bootstrap.ErrIdentity
			}
			return nil
		},
	}
}

func serveProofHTTP(ctx context.Context, ln net.Listener, config *tls.Config, accept func(time.Time) error) error {
	var used atomic.Bool
	done := make(chan error, 1)
	server := &http.Server{
		ReadTimeout: 5 * time.Second, WriteTimeout: 48 * time.Second, MaxHeaderBytes: 4096,
		ErrorLog: log.New(io.Discard, "", 0),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.RequestURI != bootstrap.Endpoint || r.ContentLength != 0 || !used.CompareAndSwap(false, true) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			expiry := r.TLS.PeerCertificates[0].NotAfter
			// Bound the lifetime by the controller clock even when the guest clock leads.
			if limit := time.Now().Add(5 * time.Minute); expiry.After(limit) {
				expiry = limit
			}
			err := accept(expiry)
			if err != nil {
				w.WriteHeader(http.StatusForbidden)
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
			done <- err
		}),
	}
	server.SetKeepAlivesEnabled(false)
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(tls.NewListener(ln, config)) }()
	defer server.Close()
	var result error
	select {
	case result = <-done:
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
		return result
	case result = <-stopped:
	case <-ctx.Done():
		result = ctx.Err()
	}
	// Join a possible in-flight registry write before closing the database.
	if !used.CompareAndSwap(false, true) {
		return <-done
	}
	return result
}
