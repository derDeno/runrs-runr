package host

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// Run the tool-side TLS check with the runner's own Node, before credentials
// exist. No shell, inherited proxy settings, redirects or response text.
const nodeCacheProbe = `
const req = require("node:https").get(process.argv[1], res => {
  const code = res.statusCode
  res.destroy()
  process.exit(code === 200 ? 40 : [502,503,504].includes(code) ? 41 :
    [401,403].includes(code) ? 42 : 43)
})
req.on("error", err => process.exit(
  ["ECONNREFUSED","ETIMEDOUT","EAI_AGAIN","ENETUNREACH","EHOSTUNREACH"].includes(err.code) ? 44 : 45))
`

func probeGuestCache(ctx context.Context, p GuestCachePolicy, dir string) (string, []string) {
	transport := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	return guestCacheCheck(ctx, p, dir, transport, "/etc/ssl/certs/ca-certificates.crt")
}

func guestCacheCheck(ctx context.Context, p GuestCachePolicy, dir string, transport http.RoundTripper, bundle string) (string, []string) {
	if !p.Valid() || p.Mode == "" {
		return GuestInvalid, nil
	}
	target := p.Origin + "/playwright/-/healthz"
	client := http.Client{Transport: transport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return GuestInvalid, nil
	}
	resp, err := client.Do(req)
	if err != nil {
		var cert *tls.CertificateVerificationError
		var network net.Error
		if errors.As(err, &cert) {
			return GuestTLS, nil
		}
		if ctx.Err() == nil && (errors.As(err, &network) && network.Timeout() || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH)) {
			return GuestUnavailable, nil
		}
		return GuestInvalid, nil
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case 200:
	case 502, 503, 504:
		return GuestDisabled, nil
	case 401, 403:
		return GuestDenied, nil
	default:
		return GuestInvalid, nil
	}
	var env []string
	if info, err := os.Stat(bundle); err == nil && info.Mode().IsRegular() {
		env = append(env, "NODE_EXTRA_CA_CERTS="+bundle)
	}
	for _, version := range []string{"node24", "node20"} {
		node := filepath.Join(dir, "externals", version, "bin", "node")
		if _, err := os.Stat(node); os.IsNotExist(err) {
			continue
		}
		work, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(work, node, "-e", nodeCacheProbe, target)
		cmd.Env = append([]string{"PATH=/usr/bin:/bin"}, env...)
		// Accept only explicit probe outcomes. A tool that quits before
		// performing the request must not be interpreted as a healthy mirror.
		err := cmd.Run()
		if work.Err() != nil || err == nil || cmd.ProcessState == nil {
			return GuestTool, nil
		}
		switch cmd.ProcessState.ExitCode() {
		case 40:
			return GuestMirror, append(env, "PLAYWRIGHT_DOWNLOAD_HOST="+p.Origin+"/playwright")
		case 41:
			return GuestDisabled, nil
		case 42:
			return GuestDenied, nil
		case 43:
			return GuestInvalid, nil
		case 44:
			return GuestUnavailable, nil
		default:
			return GuestTool, nil
		}
	}
	return GuestTool, nil
}
