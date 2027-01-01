package cache

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
	api "github.com/derDeno/runrs-runr/internal/cacheapi"
	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

type flight struct {
	total, received atomic.Int64
	done            chan struct{}
	err             error
}

func (f *flight) Write(b []byte) (int, error) {
	f.received.Add(int64(len(b)))
	return len(b), nil
}

type Store struct {
	aptPackages    map[string]map[string]string
	aptMu          sync.Mutex
	active         int
	capacity       chan struct{}
	source, origin string
	entries        map[string]string
	slots          chan struct{}
	mu             sync.Mutex
	dir            string
	db             *sql.DB
	client         *http.Client
	objects        map[string]api.Object
	readers        map[string]int
	flights        map[string]*flight
	tasks          map[string]api.Result
	status         api.Status
	external       atomic.Int64
}

var unavailable = errors.New("cache unavailable")
var corrupt = errors.New("integrity check failed")

func Open(dir string) (*Store, error) {
	return openSource(dir, "playwright", "", nil)
}

func openSource(dir, source, origin string, entries map[string]string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "index.db"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{
		source: source, origin: origin, entries: entries, dir: dir, db: db, client: upstream(),
		capacity: make(chan struct{}), slots: make(chan struct{}, 8),
		aptPackages: map[string]map[string]string{}, objects: map[string]api.Object{},
		readers: map[string]int{}, flights: map[string]*flight{}, tasks: map[string]api.Result{},
	}
	s.status = api.Status{
		Source: source, ScopedPurge: true, API: api.Version, Build: buildinfo.Current().Version,
		Limits: api.Limits{Enabled: true, Budget: 20 << 30, MaxFile: 512 << 20, Parallel: 3, TimeoutSeconds: 300, MaxAgeDays: 30},
	}
	if err = s.restore(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) restore() error {
	if _, err := s.db.Exec("CREATE TABLE IF NOT EXISTS metadata (id TEXT PRIMARY KEY, body BLOB NOT NULL)"); err != nil {
		return err
	}
	rows, err := s.db.Query("SELECT id,body FROM metadata")
	if err != nil {
		return err
	}
	defer rows.Close()
	var missing []string
	live := map[string]bool{}
	for rows.Next() {
		var id string
		var data []byte
		if err = rows.Scan(&id, &data); err != nil {
			return err
		}
		if id == "limits" {
			if err = json.Unmarshal(data, &s.status.Limits); err != nil {
				return err
			}
			continue
		}
		var o api.Object
		if err = json.Unmarshal(data, &o); err != nil {
			return err
		}
		digest, err := hex.DecodeString(o.SHA256)
		// A catalog change revokes access, not retention. Keep the operator's
		// pins and validate against the current catalog on every download.
		if err != nil || len(digest) != 32 || api.SourceKey(s.source, o.Path) != id || o.ID != id {
			return errors.New("invalid cache index")
		}
		info, err := os.Stat(s.path(o))
		if errors.Is(err, os.ErrNotExist) || err == nil && info.Size() != o.Size {
			missing = append(missing, id)
			continue
		}
		if err != nil {
			return err
		}
		live[o.SHA256] = true
		s.objects[id] = o
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range missing {
		if _, err = s.db.Exec("DELETE FROM metadata WHERE id=?", id); err != nil {
			return err
		}
	}
	files, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, f := range files {
		name := f.Name()
		_, e := hex.DecodeString(name)
		if strings.HasPrefix(name, "partial-") || len(name) == 64 && e == nil && !live[name] {
			if err = os.Remove(filepath.Join(s.dir, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) path(o api.Object) string { return filepath.Join(s.dir, o.SHA256) }

func (s *Store) save(id string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT OR REPLACE INTO metadata VALUES(?,?)", id, data)
	return err
}

func (s *Store) put(o api.Object) error {
	if err := s.save(o.ID, o); err != nil {
		s.status.Problem = "Storage error"
		return err
	}
	s.objects[o.ID] = o
	return nil
}

func (s *Store) unlink(o api.Object) {
	for _, other := range s.objects {
		if other.SHA256 == o.SHA256 {
			return
		}
	}
	if err := os.Remove(s.path(o)); err != nil && !os.IsNotExist(err) {
		s.status.Problem = "Storage error"
	}
}

func (s *Store) busy(id string) bool { return s.readers[id] > 0 || s.flights[id] != nil }

func (s *Store) remove(ids []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if s.busy(id) {
			return unavailable
		}
		if _, err = tx.Exec("DELETE FROM metadata WHERE id=?", id); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	for _, id := range ids {
		o := s.objects[id]
		delete(s.objects, id)
		delete(s.aptPackages, id)
		s.unlink(o)
	}
	return nil
}

func (s *Store) used() int64 {
	seen := map[string]bool{}
	var n int64
	for _, o := range s.objects {
		if !seen[o.SHA256] {
			n += o.Size
			seen[o.SHA256] = true
		}
	}
	return n
}

// Plan eviction against physical blobs. A pinned or busy reference keeps
// its blob alive. Reject an impossible admission without evicting other hits.
func (s *Store) trim(extra int64) error {
	l := s.status.Limits
	cutoff := time.Now().AddDate(0, 0, -l.MaxAgeDays)
	refs := make(map[string]int)
	var items []api.Object
	for _, o := range s.objects {
		refs[o.SHA256]++
		if !o.Pinned && !s.busy(o.ID) {
			items = append(items, o)
		}
	}
	slices.SortFunc(items, func(a, b api.Object) int { return a.LastUsed.Compare(b.LastUsed) })
	projected := s.used() + extra
	var ids []string
	for _, o := range items {
		if !o.LastUsed.Before(cutoff) && projected <= l.Budget {
			break
		}
		refs[o.SHA256]--
		if refs[o.SHA256] == 0 {
			projected -= o.Size
		}
		ids = append(ids, o.ID)
	}
	if projected > l.Budget {
		s.status.Problem = "Storage budget exhausted"
		return unavailable
	}
	if len(ids) > 0 {
		if err := s.remove(ids); err != nil {
			return err
		}
	}
	s.status.Problem = ""
	return nil
}

func (s *Store) Clean() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.trim(0); err != nil && err != unavailable {
		s.status.Problem = "Storage error"
	}
}

func (s *Store) Status() api.Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	st.Used = s.used()
	st.Active = s.active
	st.External = s.external.Load()
	var fs unix.Statfs_t
	if unix.Statfs(s.dir, &fs) == nil {
		st.Free = int64(fs.Bavail) * int64(fs.Bsize)
	} else {
		st.Problem = "Storage error"
	}
	return st
}

// A reload keeps serving the previous object until its replacement commits.
func (s *Store) ensure(ctx context.Context, o api.Object, reload bool) error {
	s.mu.Lock()
	l := s.status.Limits
	if !l.Enabled {
		s.mu.Unlock()
		return unavailable
	}
	old, exists := s.objects[o.ID]
	configured := s.entries[o.Path]
	if exists && !reload && configured != "" && configured != old.SHA256 {
		s.mu.Unlock()
		return corrupt
	}
	if exists && !reload && (!old.Index || time.Now().Before(old.Expires)) {
		s.status.Hits++
		s.mu.Unlock()
		return nil
	}
	if f := s.flights[o.ID]; f != nil {
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-f.done:
			return f.err
		}
	}
	if len(s.flights) >= 64 {
		s.mu.Unlock()
		return unavailable
	}
	f := &flight{done: make(chan struct{})}
	s.flights[o.ID] = f
	s.status.Misses++
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(l.TimeoutSeconds)*time.Second)
	defer cancel()
	if exists && o.Index && !reload {
		o.UpstreamETag = old.UpstreamETag
	}
	tmp, err := s.fetch(ctx, &o, l.MaxFile, f)
	if tmp != "" {
		defer os.Remove(tmp)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() { delete(s.flights, o.ID); close(f.done) }()
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && (!s.status.Limits.Enabled || o.Size > s.status.Limits.MaxFile) {
		err = unavailable
	}
	if err == nil && tmp == "" && exists && o.Index {
		s.status.Misses--
		s.status.Hits++
		updated := s.objects[o.ID]
		updated.Expires = o.Expires
		f.err = s.put(updated)
		return f.err
	}
	if err == nil && exists && !o.Index && old.SHA256 != o.SHA256 && configured != o.SHA256 {
		err = corrupt
	}
	if err == nil {
		extra := o.Size
		for _, other := range s.objects {
			if other.SHA256 == o.SHA256 {
				extra = 0
				break
			}
		}
		if exists && old.SHA256 != o.SHA256 {
			shared := false
			for id, other := range s.objects {
				if id != old.ID && other.SHA256 == old.SHA256 {
					shared = true
					break
				}
			}
			if !shared {
				extra -= old.Size
			}
		}
		if extra > s.status.Limits.Budget {
			err = unavailable
		} else if extra > 0 {
			err = s.trim(extra)
		}
	}
	if err == nil {
		err = os.Rename(tmp, s.path(o))
	}
	if err == nil {
		o.LastUsed = time.Now().UTC()
		o.Hits, o.Pinned = s.objects[o.ID].Hits, s.objects[o.ID].Pinned
		err = s.put(o)
		if err == nil && exists && old.SHA256 != o.SHA256 {
			s.unlink(old)
		}
		if err != nil {
			s.unlink(o)
		}
	}
	if err != nil {
		s.status.Failed++
	}
	f.err = err
	return err
}

func (s *Store) read(id string, w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	o, ok := s.objects[id]
	if !ok {
		s.mu.Unlock()
		return unavailable
	}
	s.readers[id]++
	invalid := false
	file, err := os.Open(s.path(o))
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.readers[id]--
		if s.readers[id] == 0 {
			delete(s.readers, id)
			if invalid && s.flights[id] == nil && s.objects[id].LastUsed.Equal(o.LastUsed) {
				if err := s.remove([]string{id}); err != nil {
					s.status.Problem = "Storage error"
				}
			}
		}
		s.mu.Unlock()
	}()
	h := sha256.New()
	var n int64
	if err == nil {
		defer file.Close()
		n, err = io.Copy(h, file)
	}
	if err != nil || n != o.Size || hex.EncodeToString(h.Sum(nil)) != o.SHA256 {
		s.mu.Lock()
		s.status.Failed++
		invalid = true
		s.mu.Unlock()
		return corrupt
	}
	if w == nil {
		return nil
	}
	if _, err = file.Seek(0, 0); err != nil {
		return err
	}
	s.mu.Lock()
	current := s.objects[id]
	current.Hits++
	current.LastUsed = time.Now().UTC()
	// A full index must not block an already verified download. Only
	// access statistics may be lost, never a new object's metadata.
	if err := s.put(current); err != nil {
		s.status.Failed++
	}
	s.mu.Unlock()
	if o.Index {
		w.Header().Set("Cache-Control", "no-cache")
		if s.source == "npm" || s.source == "pypi" || s.source == "node" && o.Path == "dist/index.json" {
			return s.serveIndex(w, r, o, file)
		}
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	if s.source == "playwright" {
		w.Header().Set("Content-Type", "application/zip")
	}
	w.Header().Set("ETag", fmt.Sprintf("%q", o.SHA256))
	http.ServeContent(w, r, o.Path, time.Time{}, file)
	return nil
}

func (s *Store) Download(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.WriteHeader(405)
		return
	}
	if r.URL.Path == "/livez" {
		return
	}
	if r.URL.Path == "/healthz" || r.URL.Path == "/"+s.source+"/-/healthz" {
		if !s.Status().Limits.Enabled {
			w.WriteHeader(503)
		}
		return
	}
	if s.source != "playwright" && (r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.User != nil) {
		w.WriteHeader(403)
		return
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/"+s.source+"/")
	if r.URL.RawPath != "" && s.source != "npm" && s.source != "apt" {
		ok = false
	}
	o, err := s.resolve(path)
	if !ok || err != nil || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	err = s.ensure(r.Context(), o, false)
	if err == nil {
		err = s.read(o.ID, w, r)
	}
	if err != nil {
		slog.Warn("cache download failed", "source", s.source, "object", o.ID, "error", err)
		http.Error(w, "archive unavailable", 502)
	}
}
