package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
)

// Resolve only a recorded member of this approved range. Never use a VMID,
// hardware or approval supplied by a browser to address an existing guest.
func boundInstance(ctx context.Context, j *pool.Clones, p vmProvider, name string, item pool.Config, id string) (pveConfig, pool.Config, error) {
	cfg := p.plan(item)
	var plan proxmox.Preview
	var target string
	job, err := j.Pilot(ctx, id)
	if err != nil || !item.Automatic || job.Generation != 1 || json.Unmarshal(job.Plan, &plan) != nil ||
		plan.Approval() != job.RequestID || plan.PoolApproval(item.InstanceID) != item.Approval ||
		j.DB.QueryRowContext(ctx, "SELECT external_id FROM vm_instances WHERE instance_id=? AND pool_id=? AND cluster_scope=? AND state!='deleted'", id, name, p.Scope).Scan(&target) != nil ||
		target != strconv.Itoa(plan.Target.VMID) {
		return cfg, item, errVMConflict
	}
	cfg.Target.VMID = plan.Target.VMID
	cfg.Pilot.InstanceID = id
	if cfg.Target != plan.Target || cfg.Pilot != plan.Pilot {
		return cfg, item, errVMConflict
	}
	item.InstanceID = id
	item.Approval = job.RequestID
	return cfg, item, nil
}

type scaleMember struct {
	id, state                       string
	vmid                            int
	busy, consumed, pending, failed bool
	idle                            int64
}

func members(ctx context.Context, j *pool.Clones, name string) ([]scaleMember, error) {
	rows, err := j.DB.QueryContext(ctx, `SELECT instance_id,state,external_id,consumed_at IS NOT NULL,coalesce(idle_since,0),
 EXISTS(SELECT 1 FROM reservations WHERE host='vm:'||i.instance_id AND phase!='closed'),
 EXISTS(SELECT 1 FROM vm_operations WHERE instance_id=i.instance_id AND result IS NULL),
 EXISTS(SELECT 1 FROM vm_operations WHERE instance_id=i.instance_id AND result='failed') OR EXISTS(SELECT 1 FROM vm_guest_access WHERE instance_id=i.instance_id)
 FROM vm_instances i WHERE pool_id=? AND state!='deleted' ORDER BY state!='running',state!='prepared',idle_since IS NOT NULL,idle_since DESC,external_id`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []scaleMember
	for rows.Next() {
		var v scaleMember
		if err := rows.Scan(&v.id, &v.state, &v.vmid, &v.consumed, &v.idle, &v.busy, &v.pending, &v.failed); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type realPool struct {
	m        *managedServer
	a        *managedRuntime
	p        vmProvider
	item     pool.Config
	name     string
	revision int
	policy   control.Snapshot
}

func (m *managedServer) runScaling(ctx context.Context) {
	var workers sync.WaitGroup
	defer workers.Wait()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		m.mu.Lock()
		a := m.active.Load()
		if a != nil && a.clones != nil && !m.vmIO {
			if m.scaling == nil {
				m.scaling = map[string]bool{}
			}
			// Empty string cannot be a pool name. Keep the database open during recovery.
			if !m.scaling[""] {
				m.scaling[""] = true
				workers.Go(func() {
					defer func() { m.mu.Lock(); delete(m.scaling, ""); m.mu.Unlock() }()
					if err := m.recoverAccess(ctx, a.clones); err != nil && ctx.Err() == nil {
						m.log.Warn("guest access recovery incomplete")
					}
				})
			}
			for name, history := range m.config.Pools {
				item := history[len(history)-1]
				p := m.config.Providers[item.Connection.ID]
				if !item.Automatic || !p.matches(item) || m.scaling[name] || (!item.Enabled && !item.Draining) {
					continue
				}
				m.scaling[name] = true
				worker := realPool{m: m, a: a, p: p, item: item, name: name, revision: len(history)}
				workers.Go(func() {
					defer func() { m.mu.Lock(); delete(m.scaling, name); m.mu.Unlock() }()
					work, cancel := context.WithTimeout(ctx, 60*time.Second)
					defer cancel()
					if err := worker.tick(work); err != nil && ctx.Err() == nil {
						m.log.Warn("Proxmox scaling incomplete", "pool", name, "provider", p.Name)
					}
				})
			}
		}
		m.mu.Unlock()
	}
}

func (w *realPool) allowed(policy control.Snapshot) bool {
	enabled, set := policy.PilotEnabled[w.item.Installation]
	return !policy.ProviderRestoreLock && !policy.StartsPaused && (!set || enabled) && policy.Installation(w.item.Installation) == control.Active
}

func (w *realPool) guard(ctx context.Context) error {
	now, err := w.m.policy.Read(ctx)
	if err != nil || now.Revision != w.policy.Revision || !w.allowed(now) {
		return errVMConflict
	}
	w.m.mu.RLock()
	defer w.m.mu.RUnlock()
	if w.m.active.Load() != w.a || len(w.m.config.Pools[w.name]) != w.revision || w.m.config.Providers[w.p.Name].Locked {
		return errVMConflict
	}
	return ctx.Err()
}

func (w *realPool) tick(ctx context.Context) error {
	var err error
	w.policy, err = w.m.policy.Read(ctx)
	if err != nil {
		return err
	}
	demand := 0
	if w.allowed(w.policy) && w.item.Enabled {
		gh, err := w.a.observer.Pilot([]int64{w.item.Installation}, []string{"vm-" + w.name})
		if err != nil {
			return err
		}
		jobs, err := gh.Queue(ctx)
		if err != nil {
			return err
		}
		for _, job := range jobs {
			if job.Installation == w.item.Installation && job.Profile == "vm-"+w.name {
				live, err := gh.Recheck(ctx, job)
				if err != nil {
					return err
				}
				if live {
					demand++
				}
				if demand >= w.item.MaxInstances {
					break
				}
			}
		}
	}
	return w.balance(ctx, demand)
}

func (w *realPool) balance(ctx context.Context, demand int) error {
	j := w.a.clones
	group, err := members(ctx, j, w.name)
	if err != nil {
		return err
	}
	var held int
	if err := j.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM reservations WHERE installation=? AND profile=? AND phase NOT IN ('closed','canceling','draining') AND actual_job=0`, w.item.Installation, "vm-"+w.name).Scan(&held); err != nil {
		return err
	}
	demand = max(0, demand-held)
	target := 0
	if w.item.Enabled {
		target = min(w.item.MaxInstances, demand+w.item.MinReady)
	}
	used := map[int]bool{}
	creating, available := 0, 0
	for _, v := range group {
		if v.failed || v.state != "running" && v.state != "stopped" && (v.state != "prepared" || v.pending) {
			creating++
		}
	}
	var tasks []func() error
	for _, v := range group {
		used[v.vmid] = true
		if v.state == "quarantined" || v.failed {
			continue
		}
		if v.pending {
			tasks = append(tasks, func() error { return w.step(ctx, v, "status") })
			if v.state != "unknown" && !v.consumed && v.state != "running" && v.state != "stopped" {
				available++
			}
			continue
		}
		if !w.allowed(w.policy) {
			continue
		}
		if v.state == "stopped" {
			op := "delete"
			if v.busy {
				op = "reconcile"
			}
			tasks = append(tasks, func() error { return w.step(ctx, v, op) })
			continue
		}
		w.m.mu.RLock()
		g := w.m.guests[v.id]
		active := g != nil && !g.finished()
		w.m.mu.RUnlock()
		if v.busy {
			continue
		}
		if v.consumed {
			if !active && v.state == "running" {
				tasks = append(tasks, func() error { return w.step(ctx, v, "stop") })
			}
			continue
		}
		if v.state == "running" || v.state == "prepared" {
			available++
			excess := available > target || v.state == "running" && available > demand
			if excess && v.idle == 0 || !excess && v.idle != 0 {
				var since any
				if excess {
					since = time.Now().UnixMilli()
				}
				if _, err := j.DB.ExecContext(ctx, "UPDATE vm_instances SET idle_since=? WHERE instance_id=? AND consumed_at IS NULL", since, v.id); err != nil {
					return err
				}
			}
			if excess && (w.item.Draining || v.idle > 0 && time.Since(time.UnixMilli(v.idle)) >= time.Duration(w.item.IdleSeconds)*time.Second) {
				if active {
					g.blocked.Store(true)
					continue
				}
				op := "stop"
				if v.state == "prepared" {
					op = "delete"
				}
				tasks = append(tasks, func() error { return w.step(ctx, v, op) })
			} else if v.state == "prepared" {
				if available <= demand && creating < w.item.MaxCreating && w.item.Enabled {
					creating++
					tasks = append(tasks, func() error { return w.step(ctx, v, "start") })
				}
			} else if !active && available <= demand && w.item.Enabled && (g == nil || !g.bound.Load()) {
				tasks = append(tasks, func() error { return w.step(ctx, v, "run") })
			}
			continue
		}
		op := map[string]string{"cloned": "configure", "configured": "resize"}[v.state]
		if op != "" {
			if w.item.Draining {
				op = "delete"
			} else {
				available++
			}
			tasks = append(tasks, func() error { return w.step(ctx, v, op) })
		}
	}
	count := min(target-available, w.item.MaxInstances-len(group), w.item.MaxCreating-creating)
	if w.allowed(w.policy) && w.item.Enabled && count > 0 {
		tasks = append(tasks, func() error { return w.create(ctx, used, count) })
	}
	failures := make([]error, len(tasks))
	var wg sync.WaitGroup
	for i, task := range tasks {
		wg.Go(func() { failures[i] = task() })
	}
	wg.Wait()
	return errors.Join(failures...)
}

func (w *realPool) step(ctx context.Context, v scaleMember, op string) error {
	cfg, item, err := boundInstance(ctx, w.a.clones, w.p, w.name, w.item, v.id)
	if err != nil {
		return err
	}
	cfg.beforeWrite = func() error {
		if err := w.guard(ctx); err != nil {
			return err
		}
		if op == "stop" || op == "delete" {
			var busy bool
			if err := w.a.clones.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM reservations WHERE host=? AND phase!='closed')", "vm:"+v.id).Scan(&busy); err != nil || busy {
				return errVMBusy
			}
		}
		return nil
	}
	if op == "reconcile" {
		if err := w.guard(ctx); err != nil {
			return err
		}
		return w.m.webSession(ctx, w.a, *w.a.clones, w.p, w.name, item, cfg, op)
	}
	if op == "run" {
		if err := w.guard(ctx); err != nil {
			return err
		}
		w.m.mu.Lock()
		defer w.m.mu.Unlock()
		if len(w.m.config.Pools[w.name]) != w.revision {
			return errVMConflict
		}
		return w.m.machineAction(ctx, w.name, item, op)
	}
	c, err := w.p.client(w.m.data)
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = executePilot(ctx, *w.a.clones, c, cfg, w.m.data, op, item.Approval, w.name, int64(w.revision), time.Duration(item.CloneSeconds)*time.Second)
	if err == nil && op == "delete" {
		w.m.mu.Lock()
		delete(w.m.guests, v.id)
		w.m.mu.Unlock()
	}
	return err
}

func (w *realPool) create(ctx context.Context, used map[int]bool, count int) error {
	gh, err := w.a.observer.Pilot([]int64{w.item.Installation}, []string{"vm-" + w.name})
	if err != nil || gh.VerifyGroup(ctx, w.item.Installation) != nil {
		return errVMRoute
	}
	// Allocate only free IDs in the approved interval. Independent live checks
	// precede the database's unique (cluster_scope, external_id) claim.
	var wg sync.WaitGroup
	defer wg.Wait()
	results := make(chan error, count)
	var diskReserved int64
	for id := w.item.VMID; id <= w.item.LastVMID() && count > 0; id++ {
		if used[id] {
			continue
		}
		if err := w.guard(ctx); err != nil {
			return err
		}
		cfg := w.p.plan(w.item)
		cfg.Target.VMID = id
		cfg.Pilot.InstanceID = "vm-" + strings.ToLower(rand.Text())
		c, err := w.p.client(w.m.data)
		if err != nil {
			return err
		}
		plan, err := c.Preview(ctx, cfg.Target, cfg.Pilot)
		c.Close()
		if errors.Is(err, provider.ErrConflict) {
			continue
		}
		if err != nil {
			return err
		}
		if plan.PoolApproval(w.item.InstanceID) != w.item.Approval {
			return errVMConflict
		}
		diskReserved += plan.Target.DiskGiB << 30
		if plan.AvailableBytes < diskReserved {
			return provider.ErrCapacity
		}
		count--
		wg.Go(func() { results <- w.clone(ctx, cfg, plan.Approval()) })
	}
	wg.Wait()
	close(results)
	var failures []error
	for err := range results {
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (w *realPool) clone(ctx context.Context, cfg pveConfig, approval string) error {
	cfg.automaticPool = &w.item
	cfg.beforeWrite = func() error { return w.guard(ctx) }
	c, err := w.p.client(w.m.data)
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = executePilot(ctx, *w.a.clones, c, cfg, w.m.data, "clone", approval, w.name, int64(w.revision), time.Duration(w.item.CloneSeconds)*time.Second)
	return err
}
