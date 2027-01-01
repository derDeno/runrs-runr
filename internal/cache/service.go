package cache

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	api "github.com/derDeno/runrs-runr/internal/cacheapi"
)

// Catalog is operator input, never supplied by a runner. Registry entries
// name public packages, binary entries bind an exact path to a SHA-256.
type Catalog map[string]map[string]string

type Service struct {
	stores map[string]*Store
}

func OpenService(dir, origin, raw string) (*Service, error) {
	catalog := Catalog{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &catalog); err != nil {
			return nil, err
		}
	}
	if len(catalog) > 0 {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || origin != "https://"+u.Host || u.User != nil {
			return nil, errors.New("RUNRS_CACHE_ORIGIN must be an HTTPS origin without a path")
		}
	}
	if _, ok := catalog["playwright"]; ok {
		return nil, errors.New("Playwright is already configured")
	}
	catalog["playwright"] = nil
	names := make([]string, 0, len(catalog))
	for name, entries := range catalog {
		if !slices.Contains(api.Sources, name) || !validCatalog(name, entries) {
			return nil, errors.New("invalid cache catalog for " + name)
		}
		names = append(names, name)
	}
	slices.Sort(names)
	service := &Service{stores: map[string]*Store{}}
	// Keep the original Playwright database in place during upgrades.
	slots := make(chan struct{}, 8)
	for _, name := range names {
		root := dir
		if name != "playwright" {
			root = filepath.Join(dir, "sources", name)
		}
		s, err := openSource(root, name, origin, catalog[name])
		if err != nil {
			service.Close()
			return nil, err
		}
		s.slots = slots
		s.status.Sources = names
		service.stores[name] = s
	}
	return service, nil
}

func (s *Service) Close() {
	for _, store := range s.stores {
		store.Close()
	}
}

func (s *Service) Clean() {
	for _, store := range s.stores {
		store.Clean()
	}
}

func (s *Service) Download(w http.ResponseWriter, r *http.Request) {
	name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if r.URL.Path == "/livez" || r.URL.Path == "/healthz" {
		name = "playwright"
	}
	store := s.stores[name]
	if store == nil {
		http.NotFound(w, r)
		return
	}
	store.Download(w, r)
}

func (s *Service) Management(token string) http.Handler {
	handlers := map[string]http.Handler{}
	for name, store := range s.stores {
		handlers[name] = store.management(token, s.stores)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.Header.Get(api.SourceHeader)
		if name == "" {
			name = "playwright"
		}
		if h := handlers[name]; h != nil {
			h.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}
