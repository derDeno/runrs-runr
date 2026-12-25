package main

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/acme/autocert"
)

func (m *managedServer) publicHTTPSEndpoint() endpoint {
	certificates := &autocert.Manager{
		Prompt: autocert.AcceptTOS,
		Cache:  autocert.DirCache(filepath.Join(m.data, "public-https")),
		HostPolicy: func(_ context.Context, name string) error {
			active := m.active.Load()
			if active == nil || active.publicOrigin == nil || !strings.EqualFold(name, active.publicOrigin.Hostname()) {
				return errors.New("hostname does not match the configured controller HTTPS address")
			}
			return nil
		},
	}
	config := certificates.TLSConfig()
	config.MinVersion = tls.VersionTLS12
	config.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		// Check the configured hostname even when the certificate is cached.
		return nil, certificates.HostPolicy(hello.Context(), hello.ServerName)
	}
	return endpoint{
		handler:      http.HandlerFunc(m.servePublicHTTPS),
		tls:          config,
		readTimeout:  45 * time.Second, // The initial handshake can obtain a certificate via ACME.
		writeTimeout: 75 * time.Second,
	}
}

func (m *managedServer) servePublicHTTPS(w http.ResponseWriter, r *http.Request) {
	active := m.active.Load()
	if active == nil || active.publicOrigin == nil || !strings.EqualFold(r.Host, active.publicOrigin.Host) {
		http.NotFound(w, r)
		return
	}
	m.serveRequest(w, r, false)
}
