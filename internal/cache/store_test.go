package cache

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/derDeno/runrs-runr/internal/cacheapi"
)

const path1 = "builds/chromium/1169/chromium-linux.zip"
const path2 = "builds/chromium/1170/chromium-linux.zip"

func fixture(t *testing.T, body string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, err := w.Create("chrome")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newStore(t *testing.T, handler http.HandlerFunc) *Store {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	target, _ := url.Parse(server.URL)
	s.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Host = target.Host
		return server.Client().Transport.RoundTrip(r)
	})
	return s
}

func download(s *Store, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/playwright/"+path, nil)
	r.Header.Set("Authorization", "Bearer private")
	r.Header.Set("Cookie", "secret")
	w := httptest.NewRecorder()
	s.Download(w, r)
	return w
}

func TestCoalesceRestartCorruption(t *testing.T) {
	data := fixture(t, "first")
	var count atomic.Int32
	s := newStore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization")+r.Header.Get("Cookie") != "" {
			t.Error("forwarded credentials")
		}
		count.Add(1)
		time.Sleep(50 * time.Millisecond)
		w.Write(data)
	})
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			w := download(s, path1)
			if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
				t.Error("invalid download")
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 || s.Status().External != int64(len(data)) {
		t.Fatal(s.Status())
	}
	o := s.objects[api.Key(path1)]
	if o.Hits != 5 {
		t.Fatal(o)
	}
	s.Close()
	for _, file := range []string{"partial-crash", strings.Repeat("a", 64)} {
		if err := os.WriteFile(filepath.Join(s.dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	restored, err := Open(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if download(restored, path1).Code != 200 {
		t.Fatal("missing warm hit")
	}
	for _, file := range []string{"partial-crash", strings.Repeat("a", 64)} {
		if _, err := os.Stat(filepath.Join(s.dir, file)); !os.IsNotExist(err) {
			t.Fatal("orphan")
		}
	}
	if err = os.WriteFile(s.path(o), make([]byte, len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	if download(restored, path1).Code != 502 || len(restored.objects) != 0 {
		t.Fatal("served corrupt bytes")
	}
}

func TestRejectInvalidResponsesAndKeepPrevious(t *testing.T) {
	data := fixture(t, "good")
	var mode atomic.Int32
	s := newStore(t, func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 1:
			w.Header().Set("Content-Length", strconv.Itoa(len(data)+10))
		case 2:
			w.Header().Set("Cache-Control", "public, no-store")
		case 3:
			w.Header().Set("Cache-Control", "private")
		case 4:
			w.WriteHeader(206)
		case 5:
			w.Header().Set("Content-MD5", "bad")
		case 6:
			io.WriteString(w, "error")
			return
		case 7:
			w.WriteHeader(500)
		case 8:
			w.Header().Set("Location", "https://127.0.0.1/")
			w.WriteHeader(302)
			return
		case 9:
			w.Header().Set("Content-Digest", "sha-256=:invalid:")
		}
		w.Write(data)
	})
	if download(s, path1).Code != 200 {
		t.Fatal("seed")
	}
	for i := 1; i <= 9; i++ {
		mode.Store(int32(i))
		if download(s, path2).Code != 502 || len(s.objects) != 1 {
			t.Fatalf("cached invalid response %d", i)
		}
	}
	o, _ := parse(path1)
	if s.ensure(context.Background(), o, true) == nil || !bytes.Equal(download(s, path1).Body.Bytes(), data) {
		t.Fatal("lost intact archive")
	}
}

func TestPinsBudgetAndPreview(t *testing.T) {
	data := fixture(t, "test")
	other := fixture(t, "new")
	s := newStore(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "1171") {
			w.Write(other)
			return
		}
		w.Write(data)
	})
	for _, path := range []string{path1, path2} {
		if download(s, path).Code != 200 {
			t.Fatal(path)
		}
	}
	req := api.Request{}
	preview, _ := s.purge(req, false)
	if preview.Count != 2 || preview.Bytes != int64(len(data)) {
		t.Fatal(preview)
	}
	req.Preview = preview.Preview
	id := api.Key(path1)
	if _, err := s.change("objects/"+id+"/pin", req); err != nil {
		t.Fatal(err)
	}
	if _, err := s.purge(req, true); err == nil {
		t.Fatal("stale preview accepted")
	}
	preview, _ = s.purge(req, false)
	if preview.Count != 1 || preview.Bytes != 0 {
		t.Fatal(preview)
	}
	s.readers[api.Key(path2)] = 1
	if p, _ := s.purge(api.Request{IncludePins: true}, false); p.Count != 1 || p.Bytes != 0 {
		t.Fatal(p)
	}
	delete(s.readers, api.Key(path2))
	s.status.Limits.Budget = int64(len(data))
	if download(s, strings.Replace(path1, "1169", "1171", 1)).Code != 502 || download(s, path1).Code != 200 {
		t.Fatal("budget")
	}
	req.IncludePins = true
	preview, _ = s.purge(req, false)
	req.Preview = preview.Preview
	if _, err := s.purge(req, true); err != nil || s.used() != 0 {
		t.Fatal(err)
	}
}

func TestIsolation(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "169.254.169.254", "10.0.0.1", "192.168.1.1", "100.64.1.1", "::1", "fc00::1", "::ffff:127.0.0.1", "168.63.129.16"} {
		if public(netip.MustParseAddr(ip)) {
			t.Error(ip)
		}
	}
	for _, raw := range []string{"http://cdn.playwright.dev/builds/x", "https://evil.example/", "https://storage.googleapis.com/other", "https://cdn.playwright.dev@localhost/"} {
		u, _ := url.Parse(raw)
		if allowed(u) {
			t.Error(raw)
		}
	}
	for _, path := range []string{"builds/chromium/1169/chromium-headless-shell-linux-arm64.zip", "builds/cft/149.0.1.2/linux-arm64/chrome-linux-arm64.zip", "builds/webkit/1150/webkit-ubuntu-22.04-arm64.zip"} {
		o, err := parse(path)
		if err != nil || o.Platform != "linux-arm64" {
			t.Error(path)
		}
	}
	s := newStore(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected fetch") })
	for _, path := range []string{"../admin", "https://evil.test/", path1 + "?url=x", "builds/chromium/latest/chromium-linux.zip", "builds/%63hromium/1169/chromium-linux.zip"} {
		if download(s, path).Code != 404 {
			t.Error(path)
		}
	}
	r := httptest.NewRequest("GET", "/v1/status", nil)
	w := httptest.NewRecorder()
	s.Management("secret").ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
	r.Header.Set("Authorization", "Bearer secret")
	w = httptest.NewRecorder()
	s.Download(w, r)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
	w = httptest.NewRecorder()
	s.Management("secret").ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
}

func TestPrefetchRecovery(t *testing.T) {
	data := fixture(t, "pin")
	s := newStore(t, func(w http.ResponseWriter, r *http.Request) { w.Write(data) })
	task, err := s.change("prefetch", api.Request{Path: path1, Pin: true})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.mu.Lock()
		state := s.tasks[task.ID].State
		s.mu.Unlock()
		if state == "Completed" {
			break
		}
		if state == "Failed" || time.Now().After(deadline) {
			t.Fatal(state)
		}
		time.Sleep(time.Millisecond)
	}
	o := s.objects[api.Key(path1)]
	if !o.Pinned {
		t.Fatal("not pinned")
	}
	s.Close()
	if err = os.Remove(s.path(o)); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := Open(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer rebuilt.Close()
	rebuilt.client = s.client
	if len(rebuilt.objects) != 0 || download(rebuilt, path1).Code != 200 {
		t.Fatal("failed to restore missing content")
	}
}

func TestAgeAndBudgetEviction(t *testing.T) {
	data := fixture(t, "old")
	newer := fixture(t, "new")
	s := newStore(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "1170") {
			w.Write(newer)
		} else {
			w.Write(data)
		}
	})
	for _, p := range []string{path1, path2} {
		if download(s, p).Code != 200 {
			t.Fatal(p)
		}
	}
	s.status.Limits.Budget = int64(len(newer))
	s.Clean()
	if len(s.objects) != 1 || s.objects[api.Key(path2)].Path != path2 {
		t.Fatal("did not evict least recently used")
	}
	o := s.objects[api.Key(path2)]
	o.LastUsed = time.Now().AddDate(0, 0, -31)
	if err := s.put(o); err != nil {
		t.Fatal(err)
	}
	s.Clean()
	if len(s.objects) != 0 {
		t.Fatal("expired archive retained")
	}
}

func TestReadOnlyIndexPreservesVerifiedHits(t *testing.T) {
	data := fixture(t, "verified")
	s := newStore(t, func(w http.ResponseWriter, r *http.Request) { w.Write(data) })
	if download(s, path1).Code != 200 {
		t.Fatal("seed")
	}
	if _, err := s.db.Exec("PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	if w := download(s, path1); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatal("failed to serve a verified hit when statistics could not be saved")
	}
	if download(s, path2).Code != 502 || len(s.objects) != 1 || s.Status().Problem != "Storage error" {
		t.Fatal("failed index update was not reported", s.Status())
	}
	if _, err := s.db.Exec("PRAGMA query_only=OFF"); err != nil {
		t.Fatal(err)
	}
	if download(s, path1).Code != 200 || download(s, path2).Code != 200 {
		t.Fatal("storage did not recover")
	}
}

func TestFreshGuestsShareOnlyCompleteArchives(t *testing.T) {
	data := fixture(t, "public browser")
	var calls atomic.Int32
	store := newStore(t, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Write(data[:len(data)/2])
			return
		case 2:
			w.Header().Set("Content-Digest", "sha-256=:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=:")
		}
		w.Write(data)
	})
	server := httptest.NewTLSServer(http.HandlerFunc(store.Download))
	defer server.Close()
	for i := range 4 {
		// Each guest has its own transport and empty, disposable working directory.
		guest := &http.Client{Transport: server.Client().Transport.(*http.Transport).Clone()}
		dir := t.TempDir()
		resp, err := guest.Get(server.URL + "/playwright/" + path1)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		guest.CloseIdleConnections()
		if err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			if resp.StatusCode != 502 || store.Status().Used != 0 || calls.Load() != int32(i+1) {
				t.Fatal("published or retried a failed archive", store.Status())
			}
			continue
		}
		if resp.StatusCode != 200 || !bytes.Equal(raw, data) {
			t.Fatal("wrong archive")
		}
		if err := os.WriteFile(filepath.Join(dir, "browser.zip"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 3 || store.Status().Hits != 1 || store.Status().Failed != 2 {
		t.Fatal(calls.Load(), store.Status())
	}
}
