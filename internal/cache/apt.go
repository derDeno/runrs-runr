package cache

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"

	api "github.com/derDeno/runrs-runr/internal/cacheapi"
)

// Only accept by-hash lists named by a verified InRelease for this exact
// pocket, component and architecture. The digest in the URL alone is input
// from a runner and is not sufficient to authorize a package list.
func (s *Store) aptListHash(ctx context.Context, o api.Object) (string, error) {
	parts := strings.Split(o.Path, "/")
	if len(parts) != 8 {
		return "", unsupported
	}
	release := strings.Join(parts[:3], "/") + "/InRelease"
	data, err := s.indexBytes(ctx, release)
	if err != nil {
		return "", err
	}
	prefix := strings.Join(parts[3:5], "/") + "/Packages."
	for line := range strings.SplitSeq(string(data), "\n") {
		cols := strings.Fields(line)
		if len(cols) == 3 && cols[0] == path.Base(o.Path) && (cols[2] == prefix+"xz" || cols[2] == prefix+"gz") {
			return cols[0], nil
		}
	}
	return "", corrupt
}

func parsePackages(r io.Reader) (map[string]string, error) {
	entries := map[string]string{}
	scan := bufio.NewScanner(io.LimitReader(r, 512<<20))
	scan.Buffer(make([]byte, 64<<10), 1<<20)
	var filename, digest string
	for scan.Scan() {
		line := scan.Text()
		switch {
		case strings.HasPrefix(line, "Filename: "):
			filename = strings.TrimPrefix(line, "Filename: ")
		case strings.HasPrefix(line, "SHA256: "):
			digest = strings.TrimPrefix(line, "SHA256: ")
		case line == "":
			if strings.HasPrefix(filename, "pool/") && hash256.MatchString(digest) {
				entries[filename] = digest
			}
			filename, digest = "", ""
		}
	}
	if scan.Err() != nil || len(entries) == 0 {
		return nil, corrupt
	}
	return entries, nil
}

func (s *Store) packageHashes(ctx context.Context, list api.Object) (map[string]string, error) {
	s.mu.Lock()
	cached := s.aptPackages[list.ID]
	f, err := os.Open(s.path(list))
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if cached != nil {
		return cached, nil
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil || hex.EncodeToString(h.Sum(nil)) != list.SHA256 {
		return nil, corrupt
	}
	if _, err = f.Seek(0, 0); err != nil {
		return nil, err
	}
	var entries map[string]string
	if gz, e := gzip.NewReader(f); e == nil {
		entries, err = parsePackages(gz)
		gz.Close()
	} else {
		if _, err = f.Seek(0, 0); err != nil {
			return nil, err
		}
		cmd := exec.CommandContext(ctx, "xz", "--decompress", "--stdout", "--memlimit-decompress=128MiB")
		cmd.Stdin = f
		pipe, e := cmd.StdoutPipe()
		if e != nil {
			return nil, e
		}
		if e = cmd.Start(); e != nil {
			return nil, e
		}
		entries, err = parsePackages(pipe)
		pipe.Close()
		if cmd.Wait() != nil {
			return nil, corrupt
		}
	}
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.objects[list.ID].SHA256 == list.SHA256 {
		s.aptPackages[list.ID] = entries
	}
	s.mu.Unlock()
	return entries, nil
}

func (s *Store) aptDebHash(ctx context.Context, o api.Object) (string, error) {
	// Rebuild lazily from verified lists after restart. Serialize first reads
	// so parallel installs don't decompress the same large index repeatedly.
	s.aptMu.Lock()
	defer s.aptMu.Unlock()
	host, filename, _ := strings.Cut(o.Path, "/")
	var lists []api.Object
	s.mu.Lock()
	for _, item := range s.objects {
		if strings.HasPrefix(item.Path, host+"/dists/") && strings.Contains(item.Path, "/by-hash/") {
			if _, err := s.resolve(item.Path); err == nil {
				lists = append(lists, item)
			}
		}
	}
	s.mu.Unlock()
	var hash string
	for _, item := range lists {
		entries, err := s.packageHashes(ctx, item)
		if err != nil {
			return "", err
		}
		if h := entries[filename]; h != "" {
			if hash != "" && hash != h {
				return "", corrupt
			}
			hash = h
		}
	}
	if hash == "" {
		return "", unsupported
	}
	return hash, nil
}
