package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/admin"
	api "github.com/derDeno/runrs-runr/internal/cacheapi"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/webui"
)

func (c managedConfig) cacheFor(name string) string {
	mode := c.CacheHosts[name]
	if mode == "preferred" || mode == "" && c.CachePreferred {
		return c.CacheOrigin
	}
	return ""
}

func (c managedConfig) guestCache(name string) host.GuestCachePolicy {
	if mode := c.CachePools[name]; mode != "" {
		return host.GuestCachePolicy{Mode: mode, Origin: c.CacheOrigin}
	}
	return host.GuestCachePolicy{}
}

type cacheHost struct {
	Mode, Desired, Reported    string
	Fallback, Fresh, Supported bool
}

type poolCacheStats struct {
	Mirror, Direct, Blocked int
}

type cacheView struct {
	Source string
	webui.Page
	webui.Scheduling
	Revision                         int
	Origin                           string
	Preferred, Available, Compatible bool
	Hosts                            map[string]cacheHost
	Pools                            map[string]string
	GuestStats                       map[string]poolCacheStats
	Pins                             map[string]string
	Status                           api.Status
	Objects                          api.List
	Result                           api.Result
	IncludePins, AllSources          bool
	PurgePackage                     string
}

var cacheID = regexp.MustCompile("^[0-9a-f]{64}$")
var taskID = regexp.MustCompile("^[A-Za-z0-9]{20,64}$")
var cacheClient = &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var cacheError = errors.New("Cache request failed. Check the service and refresh the page.")

func (v *cacheView) callCache(ctx context.Context, path string, body *api.Request, out any) error {
	origin, token := os.Getenv("RUNRS_CACHE_ADMIN"), strings.TrimSpace(os.Getenv("RUNRS_CACHE_TOKEN"))
	if !host.ValidCacheOrigin(origin) || len(token) < 32 {
		return cacheError
	}
	method := "GET"
	var data []byte
	if body != nil {
		method = "POST"
		data, _ = json.Marshal(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, origin+"/v1/"+path, bytes.NewReader(data))
	if err != nil {
		return cacheError
	}
	req.Header.Set(api.SourceHeader, v.Source)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := cacheClient.Do(req)
	if err != nil {
		return cacheError
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out) != nil {
		return cacheError
	}
	return nil
}

// These settings affect future bundles and new guest sessions. Updating them does not require
// restarting the scheduler or live relay.
func (m *managedServer) saveCache(r *http.Request, update func(*managedConfig) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next, err := m.copyConfig(revision(r))
	if err != nil {
		return err
	}
	if err = update(&next); err != nil {
		return err
	}
	data, err := json.Marshal(next)
	if err != nil {
		return cacheError
	}
	if _, err = m.db.ExecContext(r.Context(), "UPDATE managed_config SET body=? WHERE id=1", data); err != nil {
		return cacheError
	}
	m.config = next
	m.revision++
	return nil
}

func (m *managedServer) cacheAction(r *http.Request, v *cacheView) error {
	form := r.PostForm
	action, id := form.Get("action"), form.Get("id")
	if action == "settings" {
		return m.saveCache(r, func(c *managedConfig) error {
			c.CacheOrigin = strings.TrimSpace(form.Get("origin"))
			c.CachePreferred = form.Has("preferred")
			c.CacheHosts = map[string]string{}
			need := c.CachePreferred
			for name, h := range c.Hosts {
				if !strings.HasPrefix(h.Platform, "linux-") {
					continue
				}
				switch mode := form.Get("mode." + name); mode {
				case "":
				case "off", "preferred":
					c.CacheHosts[name] = mode
					need = need || mode == "preferred"
				default:
					return cacheError
				}
			}
			if c.CachePools == nil {
				c.CachePools = map[string]string{}
			}
			for key, vals := range form {
				name, ok := strings.CutPrefix(key, "pool.")
				if !ok {
					continue
				}
				item, exists := c.Pools.Current(name)
				if !exists || !item.ManagedVM() || len(vals) != 1 {
					return cacheError
				}
				switch vals[0] {
				case "off":
					delete(c.CachePools, name)
				case "preferred", "required":
					c.CachePools[name] = vals[0]
				default:
					return cacheError
				}
			}
			if (need || len(c.CachePools) > 0 || c.CacheOrigin != "") && !host.ValidCacheOrigin(c.CacheOrigin) {
				return errors.New("Enter an HTTPS origin without a path.")
			}
			return nil
		})
	}
	if !v.Compatible {
		return cacheError
	}
	if action == "pin" || action == "unpin" || action == "purge" || action == "prefetch" {
		m.mu.RLock()
		stale := revision(r) != m.revision
		m.mu.RUnlock()
		if stale {
			return cacheError
		}
	}
	req := api.Request{IncludePins: form.Has("include"), Pin: form.Has("pin")}
	path := ""
	var pinPath string
	switch action {
	case "limits":
		number := func(key string) int { n, _ := strconv.Atoi(form.Get(key)); return n }
		req.Limits = api.Limits{Enabled: form.Has("enabled"), Budget: int64(number("budget")), MaxFile: int64(number("file")), Parallel: number("parallel"), TimeoutSeconds: number("timeout"), MaxAgeDays: number("age")}
		path = "sources/" + v.Source
	case "preview", "purge":
		path = "purge/preview"
		req.AllSources = form.Has("all")
		req.Package = strings.TrimSpace(form.Get("purgePackage"))
		if (req.AllSources || req.Package != "") && !v.Status.ScopedPurge {
			return cacheError
		}
		if req.AllSources && req.Package != "" || form.Has("purgePackage") && req.Package == "" {
			return cacheError
		}
		v.IncludePins, v.AllSources, v.PurgePackage = req.IncludePins, req.AllSources, req.Package
		if action == "purge" {
			path = "purge"
			req.Preview = form.Get("preview")
		}
	case "prefetch":
		path = "prefetch"
		req.Path = strings.TrimSpace(form.Get("path"))
	case "pin", "unpin", "delete", "reload", "verify":
		if !cacheID.MatchString(id) {
			return cacheError
		}
		path = "objects/" + id + "/" + action
		if action == "pin" {
			var obj api.Object
			if v.callCache(r.Context(), "objects/"+id, nil, &obj) != nil {
				return cacheError
			}
			pinPath = obj.Path
		}
	default:
		return cacheError
	}
	if err := v.callCache(r.Context(), path, &req, &v.Result); err != nil {
		return err
	}
	if action == "pin" || action == "unpin" || action == "purge" && req.IncludePins || action == "prefetch" && req.Pin {
		return m.saveCache(r, func(c *managedConfig) error {
			if c.CachePins == nil {
				c.CachePins = map[string]string{}
			}
			switch action {
			case "pin":
				c.CachePins[id] = pinPath
			case "prefetch":
				c.CachePins[api.SourceKey(v.Source, req.Path)] = req.Path
			case "purge":
				for _, key := range v.Result.RemovedPins {
					delete(c.CachePins, key)
				}
			default:
				delete(c.CachePins, id)
			}
			return nil
		})
	}
	return nil
}

func (m *managedServer) cachePage(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	source := r.URL.Query().Get("source")
	if source == "" {
		source = "playwright"
	}
	if !slices.Contains(api.Sources, source) {
		http.NotFound(w, r)
		return
	}
	v := cacheView{Source: source, Page: webui.New(r, "Central cache", admin.CSRF(r), true), Hosts: map[string]cacheHost{}}
	refresh := func() {
		v.Available = v.callCache(ctx, "status", nil, &v.Status) == nil
		v.Compatible = v.Available && v.Status.API == api.Version && (v.Status.Source == source || source == "playwright" && v.Status.Source == "")
	}
	refresh()
	if r.Method == "POST" {
		err := m.cacheAction(r, &v)
		slog.Info("cache configuration", "source", source, "actor", "admin", "action", r.PostForm.Get("action"), "success", err == nil)
		if err != nil {
			webui.JSON(w, 400, map[string]string{"Notice": err.Error()})
			return
		}
		v.Notice = "Cache request accepted"
		refresh()
	}
	m.mu.RLock()
	c := m.config
	v.Revision = m.revision
	v.Origin = c.CacheOrigin
	v.Preferred = c.CachePreferred
	v.Pools = map[string]string{}
	for name := range c.Pools {
		item, _ := c.Pools.Current(name)
		if item.ManagedVM() {
			mode := c.CachePools[name]
			if mode == "" {
				mode = "off"
			}
			v.Pools[name] = mode
		}
	}
	if a := m.active.Load(); source == "playwright" && a != nil && a.clones != nil && len(v.Pools) > 0 {
		rows, err := a.clones.DB.QueryContext(ctx, `SELECT pool_id,count(*) FILTER(WHERE cache_decision='mirror'),count(*) FILTER(WHERE cache_decision='direct'),count(*) FILTER(WHERE cache_decision='blocked')
 FROM vm_instances WHERE cache_checked_at>=? GROUP BY pool_id`, time.Now().Add(-24*time.Hour).UnixMilli())
		if err == nil {
			v.GuestStats = map[string]poolCacheStats{}
			for rows.Next() {
				var name string
				var stats poolCacheStats
				if rows.Scan(&name, &stats.Mirror, &stats.Direct, &stats.Blocked) != nil {
					v.GuestStats = nil
					break
				}
				v.GuestStats[name] = stats
			}
			rows.Close()
			if rows.Err() != nil {
				v.GuestStats = nil
			}
		}
	}
	v.Pins = map[string]string{}
	for key, p := range c.CachePins {
		if key == api.SourceKey(source, p) {
			v.Pins[key] = p
		}
	}
	for name, h := range c.Hosts {
		if strings.HasPrefix(h.Platform, "linux-") {
			v.Hosts[name] = cacheHost{Mode: c.CacheHosts[name], Desired: c.cacheFor(name)}
		}
	}
	m.mu.RUnlock()
	if m.policy != nil {
		if state, err := m.policy.Read(ctx); err == nil {
			v.Pilot = m.active.Load() != nil && m.active.Load().hasActive != nil
			v.Paused = state.StartsPaused
			if m.registry != nil {
				records, _ := m.registry.List(ctx)
				for _, record := range records {
					h, ok := v.Hosts[record.Name]
					if !ok || record.Poll == nil || record.Poll.Inventory == nil {
						continue
					}
					inv := record.Poll.Inventory
					h.Supported = inv.CacheSupported
					h.Fresh = record.ReportFresh(time.Now(), state.HostTimeout())
					h.Reported = inv.CacheOrigin
					h.Fallback = inv.CacheFallback
					v.Hosts[record.Name] = h
				}
			}
		}
	}
	if v.Compatible {
		q := r.URL.Query()
		filters := url.Values{}
		for _, k := range []string{"page", "package", "platform", "version", "pin"} {
			filters.Set(k, q.Get(k))
		}
		if v.callCache(ctx, "objects?"+filters.Encode(), nil, &v.Objects) != nil {
			v.Notice = cacheError.Error()
			v.NoticeError = true
		}
		if id := q.Get("task"); taskID.MatchString(id) && r.Method == "GET" {
			if v.callCache(ctx, "tasks/"+id, nil, &v.Result) != nil {
				v.Notice = cacheError.Error()
				v.NoticeError = true
			}
		}
	}
	webui.JSON(w, 200, v)
}
