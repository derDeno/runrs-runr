package cache

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"time"

	api "github.com/derDeno/runrs-runr/internal/cacheapi"
)

const maxIndex = 32 << 20

// Metadata has its own freshness clock. Reading an object does not extend it.
func expiry(h http.Header, source string) time.Time {
	seconds := 300
	if source == "apt" {
		seconds = 0
	}
	for _, part := range strings.Split(strings.ToLower(strings.Join(h.Values("Cache-Control"), ",")), ",") {
		key, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch key {
		case "no-cache", "must-revalidate":
			seconds = 0
		case "max-age", "s-maxage":
			n, _ := strconv.Atoi(strings.Trim(v, "\""))
			seconds = min(seconds, max(0, n))
		}
	}
	age, _ := strconv.Atoi(h.Get("Age"))
	return time.Now().UTC().Add(time.Duration(max(0, seconds-max(0, age))) * time.Second)
}

func (s *Store) indexBytes(ctx context.Context, p string) ([]byte, error) {
	o, err := s.resolve(p)
	if err != nil || !o.Index {
		return nil, unsupported
	}
	if err = s.ensure(ctx, o, false); err != nil {
		return nil, err
	}
	s.mu.Lock()
	current, ok := s.objects[o.ID]
	if !ok || current.Size > maxIndex {
		s.mu.Unlock()
		return nil, unavailable
	}
	f, err := os.Open(s.path(current))
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxIndex+1))
	digest := sha256.Sum256(b)
	if err != nil || hex.EncodeToString(digest[:]) != current.SHA256 {
		return nil, corrupt
	}
	return b, nil
}

type npmVersion struct {
	Dist struct{ Tarball, Integrity string }
}

type pyFile struct {
	Filename, URL string
	Hashes        map[string]string
	Metadata      json.RawMessage `json:"core-metadata"`
}

func (s *Store) expected(ctx context.Context, o *api.Object) (string, error) {
	if o.Index || s.source == "playwright" {
		return "", nil
	}
	switch s.source {
	case "npm":
		data, err := s.indexBytes(ctx, o.Package)
		if err != nil {
			return "", err
		}
		var pack struct{ Versions map[string]npmVersion }
		if json.Unmarshal(data, &pack) != nil {
			return "", corrupt
		}
		dist := pack.Versions[o.Version].Dist
		if dist.Tarball != o.Origin || !strings.HasPrefix(dist.Integrity, "sha512-") {
			return "", corrupt
		}
		return dist.Integrity, nil
	case "pypi":
		data, err := s.indexBytes(ctx, "simple/"+o.Package+"/")
		if err != nil {
			return "", err
		}
		var index struct{ Files []json.RawMessage }
		if json.Unmarshal(data, &index) != nil {
			return "", corrupt
		}
		name, metadata := strings.CutSuffix(path.Base(o.Path), ".metadata")
		for _, raw := range index.Files {
			var file pyFile
			if json.Unmarshal(raw, &file) != nil || file.Filename != name {
				continue
			}
			u, err := url.Parse(file.URL)
			if err != nil || u.Host != "files.pythonhosted.org" || !allowed(u) || path.Base(u.Path) != name {
				return "", corrupt
			}
			o.Origin = file.URL
			digest := file.Hashes["sha256"]
			if metadata {
				o.Origin += ".metadata"
				var hashes map[string]string
				if json.Unmarshal(file.Metadata, &hashes) != nil {
					return "", corrupt
				}
				digest = hashes["sha256"]
			}
			if hash256.MatchString(digest) {
				return digest, nil
			}
		}
	case "node":
		data, err := s.indexBytes(ctx, path.Dir(o.Path)+"/SHASUMS256.txt")
		if err != nil {
			return "", err
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			cols := strings.Fields(line)
			if len(cols) == 2 && cols[1] == path.Base(o.Path) && hash256.MatchString(cols[0]) {
				return cols[0], nil
			}
		}
	case "apt":
		if strings.Contains(o.Path, "/by-hash/") {
			return s.aptListHash(ctx, *o)
		}
		return s.aptDebHash(ctx, *o)
	default:
		return s.entries[o.Path], nil
	}
	return "", corrupt
}

func (s *Store) render(o api.Object, data []byte) ([]byte, string, error) {
	mime := "application/json"
	switch s.source {
	case "npm":
		var doc map[string]json.RawMessage
		var versions map[string]json.RawMessage
		if json.Unmarshal(data, &doc) != nil || json.Unmarshal(doc["versions"], &versions) != nil || len(versions) == 0 {
			return nil, mime, corrupt
		}
		for version, raw := range versions {
			var entry map[string]json.RawMessage
			var dist map[string]json.RawMessage
			var upstreamURL string
			if json.Unmarshal(raw, &entry) != nil || json.Unmarshal(entry["dist"], &dist) != nil || json.Unmarshal(dist["tarball"], &upstreamURL) != nil {
				return nil, mime, corrupt
			}
			p := o.Package + "/-/" + path.Base(o.Package) + "-" + version + ".tgz"
			if upstreamURL != "https://registry.npmjs.org/"+p || !semver.MatchString(version) {
				delete(versions, version)
				continue
			}
			dist["tarball"], _ = json.Marshal(s.origin + "/npm/" + p)
			entry["dist"], _ = json.Marshal(dist)
			versions[version], _ = json.Marshal(entry)
		}
		if len(versions) == 0 {
			return nil, mime, corrupt
		}
		doc["versions"], _ = json.Marshal(versions)
		out, err := json.Marshal(doc)
		return out, mime, err
	case "pypi":
		mime = "application/vnd.pypi.simple.v1+json"
		var doc map[string]json.RawMessage
		var files []map[string]json.RawMessage
		if json.Unmarshal(data, &doc) != nil || json.Unmarshal(doc["files"], &files) != nil || len(files) == 0 {
			return nil, mime, corrupt
		}
		public := files[:0]
		for _, f := range files {
			var name string
			var hashes map[string]string
			if json.Unmarshal(f["filename"], &name) != nil || !fileName.MatchString(name) || json.Unmarshal(f["hashes"], &hashes) != nil || !hash256.MatchString(hashes["sha256"]) {
				continue
			}
			f["url"], _ = json.Marshal(s.origin + "/pypi/files/" + o.Package + "/" + name + "#sha256=" + hashes["sha256"])
			public = append(public, f)
		}
		if len(public) == 0 {
			return nil, mime, corrupt
		}
		doc["files"], _ = json.Marshal(public)
		out, err := json.Marshal(doc)
		return out, mime, err
	case "node":
		var releases []json.RawMessage
		if json.Unmarshal(data, &releases) != nil {
			return nil, mime, corrupt
		}
		selected := releases[:0]
		for _, raw := range releases {
			var item struct{ Version string }
			if json.Unmarshal(raw, &item) != nil {
				return nil, mime, corrupt
			}
			if _, ok := s.entries[strings.TrimPrefix(item.Version, "v")]; ok {
				selected = append(selected, raw)
			}
		}
		if len(selected) == 0 {
			return nil, mime, unsupported
		}
		out, err := json.Marshal(selected)
		return out, mime, err
	}
	return nil, mime, unsupported
}

func (s *Store) serveIndex(w http.ResponseWriter, r *http.Request, o api.Object, f *os.File) error {
	data, err := io.ReadAll(io.LimitReader(f, maxIndex+1))
	if err != nil {
		return err
	}
	rendered, mime, err := s.render(o, data)
	if err != nil {
		return err
	}
	w.Header().Set("Vary", "Accept-Encoding")
	for encoding := range strings.SplitSeq(r.Header.Get("Accept-Encoding"), ",") {
		if strings.TrimSpace(encoding) != "gzip" {
			continue
		}
		var compressed bytes.Buffer
		writer, _ := gzip.NewWriterLevel(&compressed, gzip.BestSpeed)
		if _, err := writer.Write(rendered); err != nil {
			return err
		}
		if err := writer.Close(); err != nil {
			return err
		}
		rendered = compressed.Bytes()
		w.Header().Set("Content-Encoding", "gzip")
		break
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("ETag", fmt.Sprintf("\"%x\"", sha256.Sum256(rendered)))
	http.ServeContent(w, r, o.Path, time.Time{}, bytes.NewReader(rendered))
	return nil
}

func (s *Store) validateIndex(ctx context.Context, o api.Object, f *os.File) error {
	if _, err := f.Seek(0, 0); err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxIndex+1))
	if err != nil || len(data) > maxIndex {
		return corrupt
	}
	switch {
	case s.source == "apt" && strings.HasSuffix(o.Path, "/InRelease"):
		cmd := exec.CommandContext(ctx, "gpgv", "--output", "-", "--keyring", "/usr/share/keyrings/ubuntu-archive-keyring.gpg", f.Name())
		signed, err := cmd.Output()
		if err != nil || !bytes.Contains(signed, []byte("\nSuite: "+o.Package+"\n")) || !bytes.HasSuffix(bytes.TrimSpace(data), []byte("-----END PGP SIGNATURE-----")) {
			return corrupt
		}
		return nil
	case s.source == "apt":
		return unsupported
	case s.source == "node" && strings.HasSuffix(o.Path, ".txt"):
		if !bytes.Contains(data, []byte("node-v"+o.Version+"-linux-")) {
			return corrupt
		}
		return nil
	default:
		_, _, err = s.render(o, data)
		return err
	}
}
