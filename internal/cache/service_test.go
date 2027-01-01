package cache

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	api "github.com/derDeno/runrs-runr/internal/cacheapi"
)

func publicService(t *testing.T, raw string, respond transport) *Service {
	t.Helper()
	svc, err := OpenService(t.TempDir(), "https://mirror.test", raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	for _, store := range svc.stores {
		store.client.Transport = respond
	}
	return svc
}

func getPublic(s *Service, p string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", p, nil)
	w := httptest.NewRecorder()
	s.Download(w, r)
	return w
}

func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Header: make(http.Header)}
}

func TestPublicCatalogBoundaries(t *testing.T) {
	for _, raw := range []string{`{"unknown":{"a":""}}`, `{"playwright":{}}`, `{"npm":{"@private/*":""}}`, `{"gradle":{"../file.zip":"bad"}}`, `{"apt":{"arbitrary":""}}`, `{"node":{"latest":""}}`} {
		if s, err := OpenService(t.TempDir(), "https://mirror.test", raw); err == nil {
			s.Close()
			t.Fatal(raw)
		}
	}
	svc := publicService(t, `{"npm":{"@types/estree":""},"pypi":{"idna":""},"apt":{"noble":""}}`, func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request %s", r.URL)
		return nil, unsupported
	})
	for _, p := range []string{"/npm/@private%2fother", "/npm/secret", "/npm/@types/estree/-/other-1.0.0.tgz", "/npm/@types%2festree?token=x", "/pypi/simple/internal/", "/pypi/files/idna/../foo", "/node/dist/index.json", "/apt/archive/dists/jammy/InRelease", "/apt/ports/dists/noble/main/binary-amd64/by-hash/SHA256/" + strings.Repeat("a", 64)} {
		if w := getPublic(svc, p); w.Code != 404 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	for _, key := range []string{"Authorization", "Cookie"} {
		r := httptest.NewRequest("GET", "/npm/@types%2festree", nil)
		r.Header.Set(key, "private")
		w := httptest.NewRecorder()
		svc.Download(w, r)
		if w.Code != 403 {
			t.Fatal(key)
		}
	}
}

func TestNPMRefreshAndIntegrity(t *testing.T) {
	tar := "test tarball"
	sum := sha512.Sum512([]byte(tar))
	sri := "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	count := 0
	svc := publicService(t, `{"npm":{"@types/estree":""}}`, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "registry.npmjs.org" {
			t.Fatal(r.URL)
		}
		if strings.HasSuffix(r.URL.Path, ".tgz") {
			return response(tar), nil
		}
		count++
		var res *http.Response
		if count == 2 {
			if r.Header.Get("If-None-Match") != "v1" {
				t.Fatal("missing validator")
			}
			res = response("")
			res.StatusCode = 304
		} else {
			res = response(fmt.Sprintf(`{"revision":%d,"versions":{"1.0.0":{"dist":{"integrity":%q,"tarball":"https://registry.npmjs.org/@types/estree/-/estree-1.0.0.tgz"}}}}`, count, sri))
			res.Header.Set("ETag", "v1")
		}
		if count < 3 {
			res.Header.Set("Cache-Control", "max-age=0")
		}
		return res, nil
	})
	for _, rev := range []string{"1", "1", "3", "3"} {
		w := getPublic(svc, "/npm/@types%2festree")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"revision":`+rev) || !strings.Contains(w.Body.String(), "https://mirror.test/npm/@types/estree/-/estree-1.0.0.tgz") {
			t.Fatal(w.Body)
		}
	}
	if count != 3 {
		t.Fatal(count)
	}
	p := "/npm/@types/estree/-/estree-1.0.0.tgz"
	tar = "tampered"
	if w := getPublic(svc, p); w.Code != 502 {
		t.Fatal(w.Code)
	}
	tar = "test tarball"
	if w := getPublic(svc, p); w.Body.String() != tar {
		t.Fatal(w.Body)
	}
	if w := getPublic(svc, p); w.Body.String() != tar {
		t.Fatal(w.Body)
	}
}

func TestPyPIHashes(t *testing.T) {
	wheel := fixture(t, "good")
	checksum := fmt.Sprintf("%x", sha256.Sum256(wheel))
	payload := []byte("tampered")
	svc := publicService(t, `{"pypi":{"idna":""}}`, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "pypi.org" {
			if r.Header.Get("Accept") != "application/vnd.pypi.simple.v1+json" {
				t.Fatal("wrong variant")
			}
			return response(fmt.Sprintf(`{"files":[{"filename":"idna-3.10-py3-none-any.whl","url":"https://files.pythonhosted.org/packages/x/idna-3.10-py3-none-any.whl","hashes":{"sha256":%q}}]}`, checksum)), nil
		}
		if r.URL.Host != "files.pythonhosted.org" {
			t.Fatal(r.URL)
		}
		return response(string(payload)), nil
	})
	w := getPublic(svc, "/pypi/simple/idna/")
	p := "/pypi/files/idna/idna-3.10-py3-none-any.whl"
	if w.Code != 200 || !strings.Contains(w.Body.String(), "https://mirror.test"+p+"#sha256="+checksum) {
		t.Fatal(w.Body)
	}
	if getPublic(svc, p).Code != 502 {
		t.Fatal("corrupt wheel stored")
	}
	payload = wheel
	if !bytes.Equal(getPublic(svc, p).Body.Bytes(), wheel) {
		t.Fatal("valid wheel rejected")
	}
}

func TestSourceIsolationAndLimits(t *testing.T) {
	svc := publicService(t, `{"npm":{"fixture":""},"pypi":{"fixture":""}}`, func(r *http.Request) (*http.Response, error) { return nil, unsupported })
	h := svc.Management("test")
	l := svc.stores["npm"].Status().Limits
	l.Enabled = false
	body, _ := json.Marshal(api.Request{Limits: l})
	r := httptest.NewRequest("POST", "/v1/sources/npm", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer test")
	r.Header.Set(api.SourceHeader, "npm")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || svc.stores["npm"].Status().Limits.Enabled || !svc.stores["pypi"].Status().Limits.Enabled || getPublic(svc, "/healthz").Code != 200 {
		t.Fatal(w.Code)
	}
	a, _ := svc.stores["npm"].purge(api.Request{}, false)
	if _, err := svc.stores["pypi"].purge(api.Request{Preview: a.Preview}, true); err == nil {
		t.Fatal("cross-source purge")
	}
	if !expiry(http.Header{"Cache-Control": {"max-age=600"}, "Age": {"600"}}, "npm").Before(time.Now().Add(time.Second)) {
		t.Fatal("ignored age")
	}
}

func TestPinnedTools(t *testing.T) {
	for _, source := range []string{"flutter", "android", "maven", "gradle"} {
		t.Run(source, func(t *testing.T) {
			data := fixture(t, "package")
			catalog := fmt.Sprintf(`{"%s":{"release-1.0.zip":"%x"}}`, source, sha256.Sum256(data))
			body := "bad"
			svc := publicService(t, catalog, func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != toolHosts[source]+"release-1.0.zip" {
					t.Fatal(r.URL)
				}
				return response(body), nil
			})
			p := "/" + source + "/release-1.0.zip"
			if getPublic(svc, p).Code != 502 {
				t.Fatal("tampered tool")
			}
			body = string(data)
			if getPublic(svc, p).Code != 200 || getPublic(svc, "/"+source+"/latest.zip").Code != 404 {
				t.Fatal("bad catalog resolution")
			}
		})
	}
}

func TestNodeAndUbuntuDigests(t *testing.T) {
	const name = "node-v22.14.0-linux-arm64.tar.gz"
	svc := publicService(t, `{"node":{"22.14.0":""},"apt":{"noble":""}}`, func(r *http.Request) (*http.Response, error) {
		switch path := r.URL.Path; {
		case path == "/dist/index.json":
			return response(`[{"version":"v22.14.0"},{"version":"v22.15.0"}]`), nil
		case strings.HasSuffix(path, "SHASUMS256.txt"):
			return response(fmt.Sprintf("%x  %s", sha256.Sum256([]byte("binary")), name)), nil
		case strings.HasSuffix(path, name):
			return response("broken"), nil
		default:
			return response("invalid signature"), nil
		}
	})
	if strings.Contains(getPublic(svc, "/node/dist/index.json").Body.String(), "22.15.0") {
		t.Fatal("unapproved release")
	}
	if getPublic(svc, "/node/dist/v22.14.0/"+name).Code != 502 {
		t.Fatal("bad node digest")
	}
	if getPublic(svc, "/apt/security/dists/noble-security/InRelease").Code != 502 {
		t.Fatal("bad signature")
	}
	hash := strings.Repeat("a", 64)
	packages, err := parsePackages(strings.NewReader("Filename: pool/main/p/pkg.deb\nSHA256: " + hash + "\n\n"))
	if err != nil || packages["pool/main/p/pkg.deb"] != hash {
		t.Fatal(err)
	}
}

func TestCatalogChangePreservesPinsButDeniesDownloads(t *testing.T) {
	dir := t.TempDir()
	body := "trusted"
	config := fmt.Sprintf(`{"maven":{"group/version/artifact.jar":"%x"}}`, sha256.Sum256([]byte(body)))
	open := func(raw string) *Service {
		svc, err := OpenService(dir, "https://mirror.test", raw)
		if err != nil {
			t.Fatal(err)
		}
		svc.stores["maven"].client.Transport = transport(func(*http.Request) (*http.Response, error) { return response(body), nil })
		return svc
	}
	s := open(config)
	const p = "group/version/artifact.jar"
	if getPublic(s, "/maven/"+p).Code != 200 {
		t.Fatal("initial download")
	}
	id := api.SourceKey("maven", p)
	if _, err := s.stores["maven"].change("objects/"+id+"/pin", api.Request{}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open(strings.Replace(config, "artifact.jar", "other.jar", 1))
	defer s.Close()
	if getPublic(s, "/maven/"+p).Code != 404 || !s.stores["maven"].objects[id].Pinned {
		t.Fatal("revocation changed retention")
	}
}

func TestScopedPurge(t *testing.T) {
	svc := publicService(t, `{"npm":{"one":"","two":""}}`, nil)
	pw, npm := svc.stores["playwright"], svc.stores["npm"]
	add := func(s *Store, name string, pin bool) string {
		id := api.SourceKey(s.source, name)
		if err := s.put(api.Object{ID: id, Path: name, Package: name, Pinned: pin, SHA256: id, Size: 10}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	one := add(npm, "one", true)
	two := add(npm, "two", false)
	chrome := add(pw, "chromium", true)
	call := func(req api.Request, execute bool, want int) api.Result {
		t.Helper()
		path := "/v1/purge"
		if !execute {
			path += "/preview"
		}
		b, _ := json.Marshal(req)
		r := httptest.NewRequest("POST", path, bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer test")
		r.Header.Set(api.SourceHeader, "npm")
		w := httptest.NewRecorder()
		svc.Management("test").ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d, want %d", w.Code, want)
		}
		var out api.Result
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(w.Body.String())
		}
		return out
	}
	pkg := api.Request{Package: "one", IncludePins: true}
	preview := call(pkg, false, 200)
	if preview.Count != 1 || preview.Bytes != 10 {
		t.Fatal(preview)
	}
	pkg.Preview = preview.Preview
	all := api.Request{AllSources: true, IncludePins: true}
	all.Preview = call(all, false, 200).Preview
	pw.readers[chrome]++
	call(all, true, 409)
	if len(npm.objects) != 2 || len(pw.objects) != 1 {
		t.Fatal("partial cleanup from stale preview")
	}
	out := call(pkg, true, 200)
	if len(out.RemovedPins) != 1 || out.RemovedPins[0] != one || len(npm.objects) != 1 {
		t.Fatal(out)
	}
	npm.flights[two] = &flight{}
	if result := call(all, false, 200); result.Count != 0 {
		t.Fatal(result)
	}
	delete(npm.flights, two)
	delete(pw.readers, chrome)
	all.IncludePins = false
	preview = call(all, false, 200)
	if preview.Count != 1 {
		t.Fatal(preview)
	}
	all.Preview = preview.Preview
	call(all, true, 200)
	if len(npm.objects) != 0 || !pw.objects[chrome].Pinned {
		t.Fatal("pin lost")
	}
	all.IncludePins = true
	all.Preview = call(all, false, 200).Preview
	call(all, true, 200)
	if len(pw.objects) != 0 {
		t.Fatal("global cleanup incomplete")
	}
}

func TestDisabledSourceRejectsPendingRevalidation(t *testing.T) {
	ready, resume := make(chan struct{}), make(chan struct{})
	svc := publicService(t, `{"npm":{"hello":""}}`, func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("If-None-Match") != "" {
			close(ready)
			<-resume
			res := response("")
			res.StatusCode = 304
			return res, nil
		}
		res := response(`{"versions":{"1.0.0":{"dist":{"tarball":"https://registry.npmjs.org/hello/-/hello-1.0.0.tgz"}}}}`)
		res.Header.Set("Cache-Control", "max-age=0")
		res.Header.Set("ETag", "first")
		return res, nil
	})
	if w := getPublic(svc, "/npm/hello"); w.Code != 200 {
		t.Fatal(w.Code)
	}
	result := make(chan int, 1)
	go func() { result <- getPublic(svc, "/npm/hello").Code }()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		close(resume)
		t.Fatal("missing revalidation")
	}
	s := svc.stores["npm"]
	limits := s.Status().Limits
	limits.Enabled = false
	_, err := s.change("sources/npm", api.Request{Limits: limits})
	close(resume)
	if code := <-result; err != nil || code != 502 {
		t.Fatal(code, err)
	}
}
