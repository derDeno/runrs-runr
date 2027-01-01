package cache

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	api "github.com/derDeno/runrs-runr/internal/cacheapi"
)

func (s *Store) list(r *http.Request) api.List {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	s.mu.Lock()
	defer s.mu.Unlock()
	var items []api.Object
	for _, o := range s.objects {
		if q.Get("package") != "" && q.Get("package") != o.Package ||
			q.Get("version") != "" && q.Get("version") != o.Version ||
			q.Get("platform") != "" && q.Get("platform") != o.Platform ||
			q.Get("pin") != "" && q.Get("pin") != strconv.FormatBool(o.Pinned) {
			continue
		}
		items = append(items, o)
	}
	slices.SortFunc(items, func(a, b api.Object) int { return strings.Compare(a.Path, b.Path) })
	start := min(max(0, page), len(items)/25) * 25
	end := min(start+25, len(items))
	return api.List{Items: items[start:end], More: end < len(items)}
}

// The caller holds the store lock until the preview has been checked.
func (s *Store) planPurge(req api.Request) (api.Result, []string) {
	var ids []string
	var result api.Result
	refs := map[string]int64{}
	keep := map[string]bool{}
	for id, o := range s.objects {
		if req.Package != "" && o.Package != req.Package || s.busy(id) || o.Pinned && !req.IncludePins || req.ID != "" && id != req.ID {
			keep[o.SHA256] = true
			continue
		}
		ids = append(ids, id)
		refs[o.SHA256] = o.Size
	}
	slices.Sort(ids)
	h := sha256.New()
	fmt.Fprintf(h, "%q %t %q %q\n", s.source, req.IncludePins, req.ID, req.Package)
	for _, id := range ids {
		o := s.objects[id]
		fmt.Fprintln(h, id, o.SHA256, o.Pinned)
	}
	for hash, n := range refs {
		if !keep[hash] {
			result.Bytes += n
		}
	}
	result.Count = len(ids)
	fmt.Fprint(h, result.Bytes)
	result.Preview = fmt.Sprintf("%x", h.Sum(nil))
	return result, ids
}

func (s *Store) purge(req api.Request, execute bool) (api.Result, error) {
	return s.purgeStores(req, execute, nil)
}

func (s *Store) purgeStores(req api.Request, execute bool, stores map[string]*Store) (api.Result, error) {
	targets := []*Store{s}
	if req.AllSources {
		if len(stores) == 0 || req.ID != "" || req.Package != "" {
			return api.Result{}, unavailable
		}
		targets = nil
		// Global requests from different source pages must use the same lock order.
		for _, name := range api.Sources {
			if store := stores[name]; store != nil {
				targets = append(targets, store)
			}
		}
	}
	var total api.Result
	h := sha256.New()
	fmt.Fprintln(h, s.source, req.AllSources)
	plans := make([][]string, len(targets))
	for i, store := range targets {
		store.mu.Lock()
		defer store.mu.Unlock()
		part, ids := store.planPurge(req)
		plans[i] = ids
		total.Count += part.Count
		total.Bytes += part.Bytes
		fmt.Fprintln(h, part.Preview)
	}
	total.Preview = fmt.Sprintf("%x", h.Sum(nil))
	if !execute {
		return total, nil
	}
	if req.Preview != total.Preview {
		return api.Result{}, unavailable
	}
	total.Preview = ""
	for i, store := range targets {
		ids := plans[i]
		for _, id := range ids {
			if store.objects[id].Pinned {
				total.RemovedPins = append(total.RemovedPins, id)
			}
		}
		if len(ids) != 0 {
			if err := store.remove(ids); err != nil {
				return api.Result{}, err
			}
		}
	}
	return total, nil
}

func (s *Store) start(o api.Object, reload, pin bool) (api.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tasks) >= 128 {
		for id, t := range s.tasks {
			if t.State != "Running" {
				delete(s.tasks, id)
				break
			}
		}
	}
	if len(s.tasks) >= 128 {
		return api.Result{}, unavailable
	}
	task := api.Result{ID: rand.Text(), State: "Running", ObjectID: o.ID}
	s.tasks[task.ID] = task
	go func(id string) {
		err := s.ensure(context.Background(), o, reload)
		if err == nil {
			err = s.read(o.ID, nil, nil)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err == nil && pin {
			current, ok := s.objects[o.ID]
			if !ok {
				err = unavailable
			} else {
				current.Pinned = true
				err = s.put(current)
			}
		}
		t := s.tasks[id]
		t.State = "Completed"
		t.Bytes = s.objects[o.ID].Size
		t.Total = t.Bytes
		if err != nil {
			t.State = "Failed"
		}
		s.tasks[id] = t
		slog.Info("cache task", "actor", "admin", "path", o.Path, "result", t.State)
	}(task.ID)
	return task, nil
}

func (s *Store) change(path string, req api.Request) (api.Result, error) {
	var result api.Result
	switch path {
	case "purge", "purge/preview":
		return s.purge(req, path == "purge")
	case "prefetch":
		o, err := s.resolve(req.Path)
		if err != nil {
			return result, err
		}
		return s.start(o, false, req.Pin)
	case "sources/" + s.source:
		l := req.Limits
		if l.MaxFile < 1 || l.MaxFile > 2<<30 || l.Budget < l.MaxFile || l.Budget > 1<<50 || l.Parallel < 1 || l.Parallel > 16 || l.TimeoutSeconds < 1 || l.TimeoutSeconds > 1800 || l.MaxAgeDays < 1 || l.MaxAgeDays > 3650 {
			return result, unavailable
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.save("limits", l); err != nil {
			return result, err
		}
		s.status.Limits = l
		s.signalCapacity()
		return result, nil
	}
	parts := strings.Split(path, "/")
	if len(parts) != 3 || parts[0] != "objects" {
		return result, unavailable
	}
	id, action := parts[1], parts[2]
	s.mu.Lock()
	o, ok := s.objects[id]
	if !ok {
		s.mu.Unlock()
		return result, unavailable
	}
	switch action {
	case "verify":
		s.mu.Unlock()
		return result, s.read(id, nil, nil)
	case "reload":
		s.mu.Unlock()
		fresh, err := s.resolve(o.Path)
		if err != nil {
			return result, err
		}
		return s.start(fresh, true, false)
	case "pin", "unpin":
		defer s.mu.Unlock()
		o.Pinned = action == "pin"
		return result, s.put(o)
	case "delete":
		defer s.mu.Unlock()
		if o.Pinned {
			return result, unavailable
		}
		return result, s.remove([]string{id})
	}
	s.mu.Unlock()
	return result, unavailable
}

func (s *Store) Management(token string) http.Handler {
	return s.management(token, map[string]*Store{s.source: s})
}
func (s *Store) management(token string, stores map[string]*Store) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			w.WriteHeader(401)
			return
		}
		path, ok := strings.CutPrefix(r.URL.Path, "/v1/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		var out any
		switch r.Method {
		case "GET":
			switch {
			case path == "status":
				out = s.Status()
			case path == "sources":
				limits := map[string]api.Limits{}
				for name, store := range stores {
					limits[name] = store.Status().Limits
				}
				out = limits
			case path == "objects":
				out = s.list(r)
			case strings.HasPrefix(path, "objects/"):
				s.mu.Lock()
				o, found := s.objects[strings.TrimPrefix(path, "objects/")]
				s.mu.Unlock()
				if !found {
					w.WriteHeader(404)
					return
				}
				out = o
			case strings.HasPrefix(path, "tasks/"):
				s.mu.Lock()
				t, found := s.tasks[strings.TrimPrefix(path, "tasks/")]
				if f := s.flights[t.ObjectID]; t.State == "Running" && f != nil {
					t.Bytes = f.received.Load()
					t.Total = f.total.Load()
				}
				s.mu.Unlock()
				if !found {
					w.WriteHeader(404)
					return
				}
				out = t
			default:
				w.WriteHeader(404)
				return
			}
		case "POST":
			var req api.Request
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
			dec.DisallowUnknownFields()
			if dec.Decode(&req) != nil {
				w.WriteHeader(400)
				return
			}
			var result api.Result
			var err error
			if path == "purge" || path == "purge/preview" {
				result, err = s.purgeStores(req, path == "purge", stores)
			} else {
				result, err = s.change(path, req)
			}
			slog.Info("cache action", "source", s.source, "actor", "admin", "action", path, "target", req.ID, "success", err == nil)
			if err != nil {
				w.WriteHeader(409)
				return
			}
			out = result
		default:
			w.WriteHeader(405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	})
}
