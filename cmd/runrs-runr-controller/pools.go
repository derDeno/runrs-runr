package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/simulation"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

// The existing authenticated configuration handler checks the global revision.
// Also compare the durable pool revision, since the global counter resets on boot.
func updatePool(r *http.Request, next *managedConfig) error {
	name := value(r, "name")
	revision, err := strconv.Atoi(r.PostForm.Get("pool_revision"))
	if err != nil || revision != len(next.Pools[name]) {
		return errors.New("configuration changed; reload this page and try again")
	}
	var cfg pool.Config
	dec := json.NewDecoder(strings.NewReader(r.PostForm.Get("pool")))
	dec.DisallowUnknownFields()
	if !setupName.MatchString(name) || dec.Decode(&cfg) != nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("invalid VM pool configuration")
	}
	if cfg.Kind != "simulation" || next.Providers[cfg.Connection.ID].Name != "" {
		return errors.New("invalid VM pool configuration")
	}
	if old, ok := next.Pools.Current(name); ok && old.Kind != "simulation" {
		return errors.New("invalid VM pool configuration")
	}
	if next.Pools == nil {
		next.Pools = make(pool.Catalog)
	}
	if current, ok := next.Pools.Current(name); ok && current.Equal(cfg) {
		return nil
	}
	next.Pools[name] = append(next.Pools[name], cfg)
	return nil
}

func (cfg managedConfig) validatePools() error {
	if cfg.NodeLimits != nil && !cfg.NodeLimits.valid() {
		return errNodeLimits
	}
	if cfg.Monitoring != nil && !cfg.Monitoring.valid() {
		return errMonitorLimits
	}
	for _, p := range cfg.Providers {
		if p.Manifest != nil && !p.Manifest.valid(p.DiskGiB) {
			return errManifest
		}
	}
	for name := range cfg.CachePools {
		item, exists := cfg.Pools.Current(name)
		if !exists || !item.ManagedVM() || !cfg.guestCache(name).Valid() {
			return errVMInvalid
		}
	}
	for scope, b := range cfg.ClusterBudgets {
		if !vmSegment.MatchString(scope) || !b.Valid() {
			return errVMInvalid
		}
	}
	for id, u := range cfg.Updates {
		current, ok := cfg.Pools.Current(id)
		if !ok {
			return errRollout
		}
		if u.Draft != nil {
			if u.Through != 0 || !current.Enabled || !cfg.compatibleUpdate(current, *u.Draft) {
				return errRollout
			}
		} else {
			old, ok := cfg.Pools.Revision(id, int64(u.Through))
			if !ok || u.Through >= len(cfg.Pools[id]) || !old.Enabled || !cfg.compatibleUpdate(old, current) || current.Enabled && !cfg.matchesTargets(old) {
				return errRollout
			}
		}
	}
	if err := cfg.Pools.Validate(); err != nil {
		return err
	}
	for name := range cfg.Pools {
		current, _ := cfg.Pools.Current(name)
		if current.ManagedVM() && current.Enabled && !cfg.trustedRoute(current) {
			return errGuestTrust
		}
		if current.Automatic && current.Enabled && cfg.AgentOrigin == "" {
			return errors.New("Configure the agent HTTPS address before enabling automatic scaling.")
		}
		if current.ManagedVM() && current.Enabled && !cfg.matchesTargets(current) {
			return errVMProvider
		}
		if !current.Enabled && !(current.Kind == "simulation" && current.Draining) {
			continue
		}
		for profile := range cfg.Profiles {
			if strings.EqualFold("rr-"+profile, current.Label) || profile == "vm-"+name {
				return errors.New("VM pool label conflicts with a runner profile")
			}
		}
		allowed := false
		for _, app := range cfg.Apps {
			for _, install := range app.Installations {
				if install.ID == current.Installation && install.RunnerGroupID == current.RunnerGroupID {
					allowed = true
				}
			}
		}
		if !allowed {
			return errors.New("VM pool requires a connected installation and runner group")
		}
	}
	return nil
}

// Retain simulated inventory across managed runtime replacements. A candidate
// must not change the active registry before its configuration has committed.
func (m *managedServer) poolRuntime(cfg managedConfig) *pool.Clones {
	if len(cfg.Pools) == 0 {
		return nil
	}
	clusters := map[string]provider.Provider{}
	if active := m.active.Load(); active != nil && active.clones != nil {
		for conn, adapter := range active.clones.Providers {
			clusters[conn.ClusterScope] = adapter
		}
	}
	registry := provider.Registry{}
	for _, history := range cfg.Pools {
		for _, rev := range history {
			if rev.Kind != "simulation" {
				continue
			}
			scope := rev.Connection.ClusterScope
			if clusters[scope] == nil {
				clusters[scope] = simulation.New(simulation.Config{Node: rev.Node, Storage: rev.Storage, ResourcePool: rev.ResourcePool}, time.Now)
			}
			registry[rev.Connection] = clusters[scope]
		}
	}
	return &pool.Clones{Budgets: cfg.ClusterBudgets, Providers: registry, Catalog: cfg.Pools, Now: time.Now}
}

// Observation continues even when scaling is paused or restore-locked.
func reconcilePools(ctx context.Context, clones *pool.Clones, log *slog.Logger, observer *github.Observer, operator *control.Store) {
	var ids []int64
	for name := range clones.Catalog {
		cfg, _ := clones.Catalog.Current(name)
		if (cfg.Enabled || cfg.Draining) && cfg.Kind == "simulation" && cfg.Budget != (pool.Budget{}) && !slices.Contains(ids, cfg.Installation) {
			ids = append(ids, cfg.Installation)
		}
	}
	var queue *github.Pilot
	if len(ids) > 0 {
		var err error
		queue, err = observer.Pilot(ids, nil)
		if err != nil {
			log.Warn("VM simulation queue unavailable", "error", err)
		}
	}
	prune := time.NewTicker(time.Hour)
	defer prune.Stop()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := clones.Reconcile(ctx); err != nil && ctx.Err() == nil {
			log.Warn("VM pool reconciliation incomplete", "error", err)
		}
		if queue != nil {
			if err := scalePools(ctx, clones, queue, operator, log); err != nil && ctx.Err() == nil {
				log.Warn("VM simulation scaling incomplete", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case now := <-prune.C:
			if scheduler.PruneDiagnostics(ctx, clones.DB, now) != nil && ctx.Err() == nil {
				log.Warn("guest diagnostic retention incomplete")
			}
		case <-ticker.C:
		}
	}
}

type poolQueue interface {
	Queue(context.Context) ([]github.Demand, error)
}

func scalePools(ctx context.Context, c *pool.Clones, queue poolQueue, operator *control.Store, log *slog.Logger) error {
	policy, err := operator.Read(ctx)
	if err != nil || policy.ProviderRestoreLock || policy.StartsPaused {
		return err
	}
	jobs, err := queue.Queue(ctx)
	if err != nil {
		return err
	}
	demand := map[string]int{}
	for name := range c.Catalog {
		cfg, _ := c.Catalog.Current(name)
		if cfg.Kind != "simulation" || cfg.Budget == (pool.Budget{}) || !cfg.Enabled && !cfg.Draining || policy.Installation(cfg.Installation) != control.Active {
			continue
		}
		if enabled, set := policy.PilotEnabled[cfg.Installation]; set && !enabled {
			continue
		}
		demand[name] = 0
		for _, job := range jobs {
			if job.Installation == cfg.Installation && job.Profile == "vm-"+name {
				demand[name]++
			}
		}
	}
	reports, err := c.ScaleSimulation(ctx, demand, func() error {
		now, err := operator.Read(ctx)
		if err != nil {
			return err
		}
		if now.Revision != policy.Revision || now.StartsPaused || now.ProviderRestoreLock {
			return errVMConflict
		}
		return nil
	})
	for _, r := range reports {
		log.Debug("VM simulation capacity", "pool", r.Pool, "provider", r.Provider, "demand", r.Demand, "waiting", r.Waiting, "ready", r.Ready, "started", r.Started, "retired", r.Retired, "used", r.Used, "quarantined", r.Quarantined)
	}
	return err
}
