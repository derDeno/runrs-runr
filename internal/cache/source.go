package cache

import (
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	api "github.com/derDeno/runrs-runr/internal/cacheapi"
)

var archive = regexp.MustCompile(`^builds/(chromium|ffmpeg|firefox|webkit)/([0-9]{1,9})/([a-z0-9-]+)-(linux|ubuntu-[0-9]{2}\.[0-9]{2}|debian-[0-9]{1,2})(-arm64)?\.zip$`)
var chrome = regexp.MustCompile(`^builds/cft/([0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,6}\.[0-9]{1,5})/(linux64|linux-arm64)/(chrome|chrome-headless-shell)-(linux64|linux-arm64)\.zip$`)

func parse(path string) (api.Object, error) {
	o := api.Object{ID: api.Key(path), Path: path, Platform: "linux-amd64"}
	if m := archive.FindStringSubmatch(path); len(path) < 180 && m != nil && (m[1] == m[3] || m[1] == "chromium" && m[3] == "chromium-headless-shell") {
		o.Package, o.Version = m[3], m[2]
		if m[5] != "" {
			o.Platform = "linux-arm64"
		}
		o.Origin = "https://cdn.playwright.dev/dbazure/download/playwright/" + path
	} else if m := chrome.FindStringSubmatch(path); m != nil && m[2] == m[4] {
		if m[2] == "linux-arm64" {
			o.Platform = "linux-arm64"
		}
		o.Package, o.Version = m[3], m[1]
		o.Origin = "https://cdn.playwright.dev/" + path
	} else {
		return api.Object{}, errors.New("unsupported archive")
	}
	return o, nil
}

func allowed(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.RawPath != "" || strings.Contains(u.Path, "..") {
		return false
	}
	if allowedPublic(u) {
		return true
	}
	switch u.Host {
	case "cdn.playwright.dev", "playwright.download.prss.microsoft.com":
		return strings.HasPrefix(u.Path, "/dbazure/download/playwright/builds/") || strings.HasPrefix(u.Path, "/builds/")
	case "storage.googleapis.com":
		return strings.HasPrefix(u.Path, "/chrome-for-testing-public/")
	}
	return false
}

// Only dial validated public IPv4 addresses. Never re-resolve the name
// between the address check and connect. TLS still verifies the hostname.
func public(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "168.63.129.16/32"} {
		if netip.MustParsePrefix(cidr).Contains(ip) {
			return false
		}
	}
	return true
}

func upstream() *http.Client {
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || port != "443" {
			return nil, errors.New("invalid destination")
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if public(ip) {
				conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
			}
		}
		return nil, errors.New("no public destination")
	}
	return &http.Client{
		Transport: &http.Transport{DisableCompression: true, IdleConnTimeout: time.Minute, DialContext: dial},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 4 || !allowed(r.URL) || allowedPublic(via[0].URL) || allowedPublic(r.URL) {
				return errors.New("redirect denied")
			}
			return nil
		}}
}

// Reserve per-source capacity before a global download slot. A metadata
// lookup completes before acquiring either, even with a limit of one.
func (s *Store) reserve(ctx context.Context) error {
	for {
		s.mu.Lock()
		if !s.status.Limits.Enabled {
			s.mu.Unlock()
			return unavailable
		}
		if s.active < s.status.Limits.Parallel {
			s.active++
			s.mu.Unlock()
			return nil
		}
		ready := s.capacity
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ready:
		}
	}
}

func (s *Store) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active--
	s.signalCapacity()
}

func (s *Store) signalCapacity() {
	close(s.capacity)
	s.capacity = make(chan struct{})
}

func (s *Store) fetch(ctx context.Context, o *api.Object, limit int64, progress *flight) (string, error) {
	expected, err := s.expected(ctx, o)
	if err != nil {
		return "", err
	}
	if err = s.reserve(ctx); err != nil {
		return "", err
	}
	defer s.release()
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	req, err := http.NewRequestWithContext(ctx, "GET", o.Origin, nil)
	if err != nil || !allowed(req.URL) {
		return "", errors.New("invalid source")
	}
	if o.Index {
		limit = min(limit, maxIndex)
		if o.UpstreamETag != "" {
			req.Header.Set("If-None-Match", o.UpstreamETag)
		}
		if s.source == "npm" || s.source == "pypi" {
			req.Header.Set("Accept-Encoding", "gzip")
		}
		if s.source == "pypi" {
			req.Header.Set("Accept", "application/vnd.pypi.simple.v1+json")
		}
	}
	res, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	cc := strings.ToLower(strings.Join(res.Header.Values("Cache-Control"), ","))
	if strings.Contains(cc, "private") || strings.Contains(cc, "no-store") {
		return "", errors.New("uncacheable response")
	}
	if o.Index {
		o.Expires = expiry(res.Header, s.source)
		if res.StatusCode == 304 && o.UpstreamETag != "" {
			return "", nil
		}
		o.UpstreamETag = res.Header.Get("ETag")
	}
	compressed := req.Header.Get("Accept-Encoding") == "gzip" && res.Header.Get("Content-Encoding") == "gzip"
	if res.StatusCode != 200 || res.ContentLength == 0 || res.ContentLength > limit ||
		!compressed && res.Header.Get("Content-Encoding") != "" || res.Header.Get("Content-Range") != "" ||
		(!o.Index && strings.Contains(cc, "no-cache")) ||
		(res.ContentLength < 0 && !o.Index && expected == "") ||
		(s.source == "playwright" && res.Header.Get("Set-Cookie") != "") {
		return "", errors.New("uncacheable response")
	}
	progress.total.Store(res.ContentLength)
	f, err := os.CreateTemp(s.dir, "partial-")
	if err != nil {
		return "", err
	}
	keep := false
	defer func() {
		f.Close()
		if !keep {
			os.Remove(f.Name())
		}
	}()
	h, md, crc := sha256.New(), md5.New(), crc32.New(crc32.MakeTable(crc32.Castagnoli))
	strong := sha512.New()
	wire := io.TeeReader(io.LimitReader(res.Body, limit+1), io.MultiWriter(md, crc, progress))
	payload := wire
	wireHash := h
	if compressed {
		wireHash = sha256.New()
		decoder, e := gzip.NewReader(io.TeeReader(wire, wireHash))
		if e != nil {
			return "", e
		}
		defer decoder.Close()
		payload = decoder
	}
	writer := io.MultiWriter(f, h)
	if strings.HasPrefix(expected, "sha512-") {
		writer = io.MultiWriter(writer, strong)
	}
	n, err := io.Copy(writer, io.LimitReader(payload, limit+1))
	received := progress.received.Load()
	s.external.Add(received)
	if err != nil || n == 0 || n > limit || received > limit || res.ContentLength >= 0 && received != res.ContentLength {
		return "", errors.New("incomplete download")
	}
	o.Size = n
	o.SHA256 = hex.EncodeToString(h.Sum(nil))
	o.Check = "TLS + SHA-256"
	if expected != "" {
		if strings.HasPrefix(expected, "sha512-") {
			if expected != "sha512-"+base64.StdEncoding.EncodeToString(strong.Sum(nil)) {
				return "", corrupt
			}
			o.Check += " + SRI SHA-512"
		} else if expected != o.SHA256 {
			return "", corrupt
		} else {
			o.Check += " (verified)"
		}
	}
	for _, key := range []string{"Content-MD5", "X-Goog-Hash", "Digest", "Content-Digest"} {
		for _, line := range res.Header.Values(key) {
			for _, part := range strings.Split(line, ",") {
				alg, v, _ := strings.Cut(strings.TrimSpace(part), "=")
				if key == "Content-MD5" {
					alg, v = "md5", line
				}
				sum := map[string][]byte{"md5": md.Sum(nil), "crc32c": crc.Sum(nil), "sha-256": wireHash.Sum(nil)}[strings.ToLower(alg)]
				if sum != nil {
					if base64.StdEncoding.EncodeToString(sum) != strings.Trim(v, ":") {
						return "", errors.New("checksum mismatch")
					}
					o.Check += " + " + alg
				}
			}
		}
	}
	if o.Index {
		if err = s.validateIndex(ctx, *o, f); err != nil {
			return "", err
		}
		if s.source == "apt" {
			o.Check += " + GPG"
		}
	} else if s.source == "playwright" || strings.HasSuffix(o.Path, ".zip") || strings.HasSuffix(o.Path, ".whl") {
		o.Check += " + ZIP CRC"
		z, err := zip.NewReader(f, n)
		if err != nil || len(z.File) == 0 {
			return "", errors.New("invalid ZIP")
		}
		remaining := int64(4 << 30)
		for _, file := range z.File {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			r, err := file.Open()
			if err != nil {
				return "", err
			}
			count, err := io.Copy(io.Discard, io.LimitReader(r, remaining+1))
			r.Close()
			remaining -= count
			if err != nil || remaining < 0 {
				return "", errors.New("invalid ZIP entry")
			}
		}
	} else if s.source == "apt" && strings.HasSuffix(o.Path, ".deb") {
		var magic [8]byte
		if _, err = f.ReadAt(magic[:], 0); err != nil || string(magic[:]) != "!<arch>\n" {
			return "", corrupt
		}
	}
	if err = f.Sync(); err != nil {
		return "", err
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	keep = true
	return f.Name(), nil
}
