// Package guest runs the one-shot Linux guest bootstrap before any job starts.
package guest

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
)

func New(uuid string) (bootstrap.Identity, tls.Certificate, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return bootstrap.Identity{}, tls.Certificate{}, err
	}
	id := bootstrap.Identity{UUID: uuid, Key: pub}
	if !id.Valid() {
		return bootstrap.Identity{}, tls.Certificate{}, bootstrap.ErrIdentity
	}
	now := time.Now()
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: uuid},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(5 * time.Minute),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	if err != nil {
		return bootstrap.Identity{}, tls.Certificate{}, err
	}
	return id, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

func Run(ctx context.Context, origin, caFile string) error {
	return run(ctx, origin, caFile, "/sys/class/dmi/id/product_uuid", nil)
}

// Native uses the same public identity as the proof, with a single authenticated stream.
func Native(ctx context.Context, origin, caFile string, session func(net.Conn) error) error {
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	if !filepath.IsAbs(dir) {
		return errors.New("missing systemd credential directory")
	}
	return run(ctx, origin, caFile, filepath.Join(dir, "vm-uuid"), session)
}

func run(ctx context.Context, origin, caFile, uuidPath string, session func(net.Conn) error) error {
	uuid, err := os.ReadFile(uuidPath)
	if err != nil {
		return errors.New("guest SMBIOS UUID unavailable")
	}
	id, cert, err := New(strings.ToLower(strings.TrimSpace(string(uuid))))
	if err != nil {
		return err
	}
	var roots *x509.CertPool
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		roots = x509.NewCertPool()
		if err != nil || !roots.AppendCertsFromPEM(pem) {
			return errors.New("invalid guest bootstrap CA")
		}
	}
	if session == nil {
		return prove(ctx, origin, roots, id, cert, bootstrap.File)
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.Port() == "" || u.User != nil || u.RequestURI() != "/" || u.Fragment != "" {
		return errors.New("native guest requires HTTPS origin with explicit port")
	}
	if err := publish(bootstrap.File, id); err != nil {
		return err
	}
	defer os.Remove(bootstrap.File)
	dial := tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{cert}, NextProtos: []string{bootstrap.DiagnosticProtocol, bootstrap.NativeProtocol, bootstrap.RouteProtocol + id.Fingerprint()}}}
	wait, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	for {
		conn, err := dial.DialContext(wait, "tcp", u.Host)
		if err == nil {
			defer conn.Close()
			if !bootstrap.IsNativeProtocol(conn.(*tls.Conn).ConnectionState().NegotiatedProtocol) {
				return bootstrap.ErrIdentity
			}
			return session(conn)
		}
		var tlsErr *tls.CertificateVerificationError
		if errors.As(err, &tlsErr) {
			return errors.New("untrusted guest endpoint")
		}
		select {
		case <-wait.Done():
			return wait.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func prove(ctx context.Context, origin string, roots *x509.CertPool, id bootstrap.Identity, cert tls.Certificate, path string) error {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.EscapedPath() != "" && u.EscapedPath() != "/" {
		return errors.New("guest bootstrap requires an HTTPS origin")
	}
	if err := publish(path, id); err != nil {
		return err
	}
	defer os.Remove(path)
	return postProof(ctx, u, roots, cert)
}

func publish(path string, id bootstrap.Identity) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("guest bootstrap requires a private runtime directory")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(id)
	_, err = f.Write(body)
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

func postProof(ctx context.Context, u *url.URL, roots *x509.CertPool, cert tls.Certificate) error {
	client := http.Client{
		Timeout:       50 * time.Second,
		Transport:     &http.Transport{TLSHandshakeTimeout: 5 * time.Second, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{cert}}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+u.Host+bootstrap.Endpoint, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusNoContent {
				return nil
			}
			return errors.New("guest proof rejected")
		}
		var tlsErr *tls.CertificateVerificationError
		if errors.As(err, &tlsErr) {
			return errors.New("untrusted guest bootstrap endpoint")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}
