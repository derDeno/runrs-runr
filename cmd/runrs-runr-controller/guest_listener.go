package main

import (
	"context"
	"crypto/tls"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
)

// Guests share one bootstrap address. Route only after TLS verifies possession
// of the exact key independently read through QGA for that UUID.
type guestListener struct {
	mu      sync.Mutex
	ln      net.Listener
	waiting map[string]*guestWaiter
}
type guestWaiter struct {
	identity bootstrap.Identity
	stream   chan *tls.Conn
	done     chan struct{}
}

func (l *guestListener) accept(ctx context.Context, address string, cert tls.Certificate, id bootstrap.Identity) (*tls.Conn, error) {
	l.mu.Lock()
	if !id.Valid() || l.waiting[id.UUID] != nil {
		l.mu.Unlock()
		return nil, bootstrap.ErrIdentity
	}
	if l.ln == nil {
		ln, err := net.Listen("tcp", address)
		if err != nil {
			l.mu.Unlock()
			return nil, err
		}
		l.ln = ln
		l.waiting = map[string]*guestWaiter{}
		go l.serve(ln, cert)
	}
	w := &guestWaiter{id, make(chan *tls.Conn), make(chan struct{})}
	l.waiting[id.UUID] = w
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		close(w.done)
		delete(l.waiting, id.UUID)
		if len(l.waiting) == 0 {
			l.ln.Close()
			l.ln = nil
		}
	}()
	wait, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	select {
	case <-wait.Done():
		return nil, wait.Err()
	case conn := <-w.stream:
		return conn, nil
	}
}

func (l *guestListener) serve(ln net.Listener, cert tls.Certificate) {
	slots := make(chan struct{}, 32)
	for {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			raw.Close()
			continue
		}
		go func() {
			defer func() { <-slots }()
			var target *guestWaiter
			cfg := guestTLS(cert, bootstrap.Identity{})
			cfg.NextProtos = []string{bootstrap.DiagnosticProtocol, bootstrap.NativeProtocol}
			// With TLS 1.3 the client may consider a connection established before
			// client-certificate verification. Reject premature dials at ClientHello
			// so a booting agent keeps retrying while another VM is being admitted.
			cfg.GetConfigForClient = func(h *tls.ClientHelloInfo) (*tls.Config, error) {
				l.mu.Lock()
				defer l.mu.Unlock()
				if l.ln != ln {
					return nil, bootstrap.ErrIdentity
				}
				for _, proto := range h.SupportedProtos {
					if strings.HasPrefix(proto, bootstrap.RouteProtocol) {
						for _, w := range l.waiting {
							if proto == bootstrap.RouteProtocol+w.identity.Fingerprint() {
								target = w
								return nil, nil
							}
						}
						return nil, bootstrap.ErrIdentity
					}
				}
				return nil, nil
			}
			cfg.VerifyConnection = func(s tls.ConnectionState) error {
				if len(s.PeerCertificates) != 1 || !bootstrap.IsNativeProtocol(s.NegotiatedProtocol) {
					return bootstrap.ErrIdentity
				}
				l.mu.Lock()
				w := l.waiting[s.PeerCertificates[0].Subject.CommonName]
				if l.ln != ln || target != nil && target != w {
					target = nil
				} else {
					target = w
				}
				l.mu.Unlock()
				if target == nil {
					return bootstrap.ErrIdentity
				}
				return guestTLS(cert, target.identity).VerifyConnection(s)
			}
			conn := tls.Server(raw, cfg)
			wait, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if conn.HandshakeContext(wait) == nil && target != nil {
				select {
				case target.stream <- conn:
					return
				case <-target.done:
				case <-wait.Done():
				}
			}
			raw.Close()
		}()
	}
}
