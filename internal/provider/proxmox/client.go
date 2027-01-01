// Package proxmox implements checks and controlled full clones on one PVE endpoint.
package proxmox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
)

var (
	ErrTLS      = errors.New("Proxmox TLS certificate verification failed")
	ErrResponse = errors.New("invalid Proxmox API response")
	ErrRedirect = errors.New("Proxmox redirect refused")
	tokenID     = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+![A-Za-z0-9._-]+$`)
	tokenValue  = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,256}$`)
)

type Client struct {
	base      string
	token     string
	trust     string
	http      *http.Client
	authorize func(*http.Request)
}

// New uses system roots unless a dedicated PEM trust bundle is supplied.
// Never use a proxy from the environment or follow a redirect with credentials.
func New(endpoint, id, secret string, ca []byte) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		!tokenID.MatchString(id) || !tokenValue.MatchString(secret) {
		return nil, provider.ErrInvalid
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if ca != nil {
		cfg.RootCAs = x509.NewCertPool()
		if !cfg.RootCAs.AppendCertsFromPEM(ca) {
			return nil, ErrTLS
		}
	}
	return &Client{
		base:  "https://" + u.Host + "/api2/json",
		token: id,
		trust: fmt.Sprintf("%x", sha256.Sum256(ca)),
		http: &http.Client{
			Transport:     &http.Transport{TLSClientConfig: cfg, IdleConnTimeout: 30 * time.Second},
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		authorize: func(req *http.Request) { req.Header.Set("Authorization", "PVEAPIToken="+id+"="+secret) },
	}, nil
}

func (c *Client) Close() { c.http.CloseIdleConnections() }

const maxResponse = 8 << 20

func (c *Client) get(ctx context.Context, path string, params url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return provider.ErrInvalid
	}
	req.URL.RawQuery = params.Encode()
	return c.send(req, out)
}

func (c *Client) send(req *http.Request, out any) error {
	ctx := req.Context()
	c.authorize(req)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var certErr *tls.CertificateVerificationError
		if errors.As(err, &certErr) {
			return ErrTLS
		}
		return provider.ErrTemporary
	}
	defer resp.Body.Close()
	// Never surface remote error text, headers or URLs in diagnostics.
	switch status := resp.StatusCode; {
	case status >= 300 && status < 400:
		return ErrRedirect
	case status == 401 || status == 403:
		return provider.ErrPermission
	case status == 429 || status >= 500:
		return provider.ErrTemporary
	case status != 200:
		return fmt.Errorf("%w (HTTP %d)", ErrResponse, status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return provider.ErrTemporary
	}
	var envelope struct {
		Data   json.RawMessage
		Errors json.RawMessage
	}
	if len(body) > maxResponse || json.Unmarshal(body, &envelope) != nil ||
		len(envelope.Errors) > 0 && !bytes.Equal(envelope.Errors, []byte("null")) ||
		len(envelope.Data) == 0 {
		return ErrResponse
	}
	// PUT config is synchronous and returns JSON null.
	if out == nil && bytes.Equal(envelope.Data, []byte("null")) {
		return nil
	}
	if out == nil || bytes.Equal(envelope.Data, []byte("null")) || json.Unmarshal(envelope.Data, out) != nil {
		return ErrResponse
	}
	return nil
}

// PVE uses both JSON booleans and integer flags across endpoints.
type Flag bool

func (f *Flag) UnmarshalJSON(b []byte) error {
	switch string(b) {
	case "1", "true", `"1"`:
		*f = true
	case "0", "false", `"0"`:
		*f = false
	default:
		return ErrResponse
	}
	return nil
}
