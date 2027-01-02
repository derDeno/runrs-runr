package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sort"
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
		j.DB.QueryRowContext(ctx, "SELECT external_id FROM vm_instances WHERE instance_id=? AND pool_id=? AND cluster_scope=? AND (placement_id='' OR placement_id=?) AND state!='deleted'", id, name, p.Scope, p.Name).Scan(&target) != nil ||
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
	initial                         int
	revision                        int
	previous                        *realPool
	created, prepared, started      int64
	id, state, external, placement  string
	vmid                            int
	busy, consumed, pending, failed bool
	idle                            int64
}

func members(ctx context.Context, j *pool.Clones, name string) ([]scaleMember, error) {
	rows, err := j.DB.QueryContext(ctx, `SELECT pool_revision,placement_id,instance_id,state,external_id,consumed_at IS NOT NULL,coalesce(idle_since,0),`+pool.PilotTimes+`,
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
		if err := rows.Scan(&v.revision, &v.placement, &v.id, &v.state, &v.external, &v.consumed, &v.idle, &v.created, &v.prepared, &v.started, &v.busy, &v.pending, &v.failed); err != nil {
			return nil, err
		}
		v.vmid, _ = strconv.Atoi(v.external)
		out = append(out, v)
	}
	return out, rows.Err()
}

type realPool struct {
	capacity nodeState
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
	workers.Go(func() { m.watchNodes(ctx) })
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
			policy, err := m.policy.Read(ctx)
			if err != nil || policy.ProviderRestoreLock {
				m.mu.Unlock()
				continue
			}
			if !m.scaling[""] {
				m.scaling[""] = true
				workers.Go(func() {
					defer func() { m.mu.Lock(); delete(m.scaling, ""); m.mu.Unlock() }()
					if err := m.recoverAccess(ctx, a.clones); err != nil && ctx.Err() == nil {
						m.log.Warn("guest access recovery incomplete")
					}
				})
			}
			for _, group := range m.scaleGroups(a) {
				for _, w := range group {
					m.scaling[w.name] = true
				}
				workers.Go(func() {
					defer func() {
						m.mu.Lock()
						defer m.mu.Unlock()
						for _, w := range group {
							delete(m.scaling, w.name)
						}
					}()
					for _, w := range group {
						timeout := 60 * time.Second
						if w.item.Kind == "libvirt" {
							timeout = max(120*time.Second, time.Duration(w.item.CloneSeconds)*time.Second)
						}
						work, cancel := context.WithTimeout(ctx, timeout)
						m.mu.RLock()
						_, recovering := m.recovery[w.name]
						m.mu.RUnlock()
						failed := false
						if recovering {
							entries, ok := w.inspect(work, false)
							m.mu.Lock()
							if ok {
								delete(m.recovery, w.name)
							} else {
								failed = true
								m.recovery[w.name] = entries
							}
							m.mu.Unlock()
						} else if err := w.tick(work); err != nil && ctx.Err() == nil {
							failed = true
							m.log.Warn("VM scaling incomplete", "pool", w.name, "provider", w.p.Name)
						}
						m.recordRetry(w.name, failed)
						cancel()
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
	if w.item.TemplateTest {
		demand = 1
	} else if w.allowed(w.policy) && w.item.Enabled {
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
	targets, err := w.targets(group)
	if err != nil {
		return err
	}
	w.m.mu.RLock()
	for i := range targets {
		targets[i].capacity = w.m.nodeState(targets[i].p)
	}
	w.m.mu.RUnlock()
	for i := range targets {
		x := &targets[i]
		if x.capacity.Fresh && !x.capacity.Maintenance {
			if err := x.capacity.account(ctx, j, x.p); err != nil {
				// Keep cleanup possible, but refuse new work with unknown bookings.
				x.capacity.Fresh = false
				x.capacity.limits.RequireFresh = true
			}
		}
	}
	prior, ready, initial := 0, 0, 0
	blocked := false
	for _, v := range group {
		if v.failed || v.state == "quarantined" || v.state == "unknown" {
			blocked = true
		}
		if v.previous != nil {
			prior++
			initial = v.initial
			if !v.busy && (v.pending || v.state == "stopped") {
				blocked = true
			}
		} else if !v.consumed && !v.pending && (v.state == "prepared" || v.state == "running") {
			ready++
		}
	}
	if prior == 0 {
		if err := w.m.finishUpdate(ctx, *w); err != nil {
			return err
		}
	}
	offline := map[string]bool{}
	starting := map[string]int{}
	byProvider := map[string]*realPool{}
	for i := range targets {
		byProvider[targets[i].p.Name] = &targets[i]
	}
	for _, x := range targets {
		if x.item.Kind != "libvirt" {
			continue
		}
		local := targetMembers(group, x.p.Name)
		if len(local) == 0 && (len(targets) > 1 || x.capacity.Maintenance) {
			continue
		}
		probe, err := x.localPlan(localUUID())
		if err != nil {
			return err
		}
		if x.capacity.Maintenance && len(targets) > 1 {
			work, cancel := context.WithTimeout(ctx, 5*time.Second)
			err = x.p.storageCall(work, probe.Machine, "files", local)
			cancel()
			offline[x.p.Name] = err != nil
			continue
		}
		if err = x.p.storageCall(ctx, probe.Machine, "files", local); err != nil {
			return err
		}
	}
	var held int
	if err := j.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM reservations WHERE installation=? AND profile=? AND phase NOT IN ('closed','canceling','draining') AND actual_job=0`, w.item.Installation, "vm-"+w.name).Scan(&held); err != nil {
		return err
	}
	// Avoid a clone loop during a source outage. Continue following tasks,
	// cleaning up spent guests and monitoring running jobs during the cooldown.
	w.m.mu.RLock()
	mode := w.m.config.CachePools[w.name]
	w.m.mu.RUnlock()
	var cooling bool
	if mode != "" {
		if err := j.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM vm_instances WHERE pool_id=? AND cache_mode=? AND cache_decision='blocked' AND cache_checked_at>?)`, w.name, mode, time.Now().Add(-time.Minute).UnixMilli()).Scan(&cooling); err != nil {
			return err
		}
	}
	if w.item.TemplateTest {
		// A completed or interrupted test never becomes ordinary queue capacity.
		var attempted bool
		if err := j.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM vm_instances WHERE pool_id=? AND pool_revision=? AND template_test=1)", w.name, w.revision).Scan(&attempted); err != nil {
			return err
		}
		if attempted && len(group) == 0 {
			return nil
		}
		cooling = false
		demand = 1
	} else if w.item.ManifestKey != "" {
		for _, x := range targets {
			var failed bool
			if err := j.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM vm_instances WHERE pool_id=? AND manifest_key=? AND template_result NOT IN ('','Passed') AND template_checked_at>?)", w.name, x.item.ManifestKey, time.Now().Add(-time.Minute).UnixMilli()).Scan(&failed); err != nil {
				return err
			}
			cooling = cooling || failed
		}
	}
	demand = max(0, demand-held)
	target := 0
	if w.item.Enabled {
		target = min(w.item.MaxInstances, demand+w.item.MinReady)
	}
	// Retire one reserve at a time. Wait for its replacement when the
	// requested reserve would otherwise lose another slot.
	retire := w.item.Draining || !blocked && !cooling && ready >= min(target, max(0, min(initial, w.item.MaxInstances)-prior))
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
		worker := &targets[0]
		if len(targets) > 1 {
			worker = byProvider[v.placement]
			if worker == nil {
				return errVMConflict
			}
		}
		if offline[worker.p.Name] {
			continue
		}
		maintenance := worker.capacity.Maintenance
		if v.previous != nil {
			worker = v.previous
		}
		if v.state == "quarantined" || v.failed {
			continue
		}
		if v.pending {
			tasks = append(tasks, func() error { return worker.step(ctx, v, "status") })
			if !maintenance && v.previous == nil && v.state != "unknown" && !v.consumed && v.state != "running" && v.state != "stopped" {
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
			tasks = append(tasks, func() error { return worker.step(ctx, v, op) })
			continue
		}
		w.m.mu.RLock()
		g := w.m.guests[v.id]
		active := g != nil && !g.finished()
		w.m.mu.RUnlock()
		if v.busy {
			if !active && v.state == "running" {
				tasks = append(tasks, func() error { return worker.finishInterrupted(ctx, v) })
			}
			continue
		}
		if v.consumed {
			if !active && v.state == "running" {
				tasks = append(tasks, func() error { return worker.step(ctx, v, "stop") })
			}
			continue
		}
		if maintenance || v.previous != nil {
			if active {
				g.blocked.Store(true)
				continue
			}
			if maintenance || retire {
				op := "delete"
				if v.state == "running" {
					op = "stop"
				} else if v.state != "cloned" && v.state != "configured" && v.state != "prepared" {
					continue
				}
				tasks = append(tasks, func() error { return worker.step(ctx, v, op) })
				retire = w.item.Draining
			}
			continue
		}
		// Expired reserves are retired even when demand or minReady would
		// otherwise keep them. The old slot is charged until verified deletion.
		deadline, _ := w.item.Lifecycle.AdmissionDeadline(v.state, v.created, v.prepared, v.started)
		if deadline != 0 && j.Now().UnixMilli() >= deadline {
			if active {
				g.blocked.Store(true)
				continue
			}
			switch v.state {
			case "running":
				tasks = append(tasks, func() error { return worker.step(ctx, v, "stop") })
			case "cloned", "configured", "prepared":
				tasks = append(tasks, func() error { return worker.step(ctx, v, "delete") })
			}
			continue
		}
		if (w.item.Kind == "libvirt" || w.item.ManifestKey != "") && v.state == "running" && g != nil && g.finished() {
			tasks = append(tasks, func() error { return worker.step(ctx, v, "stop") })
			continue
		}
		if v.state == "running" || v.state == "prepared" {
			key := worker.p.nodeKey()
			canStart := worker.capacity.allows(w.item.Resources.MemoryMiB + worker.capacity.StartingMiB + starting[key])
			if v.state == "prepared" && !canStart && available < demand {
				continue
			}
			available++
			excess := available > target || v.state == "running" && available > demand
			if excess && v.idle == 0 || !excess && v.idle != 0 {
				var since any
				if excess {
					since = j.Now().UnixMilli()
				}
				if _, err := j.DB.ExecContext(ctx, "UPDATE vm_instances SET idle_since=? WHERE instance_id=? AND consumed_at IS NULL", since, v.id); err != nil {
					return err
				}
			}
			if excess && (w.item.Draining || v.idle > 0 && j.Now().Sub(time.UnixMilli(v.idle)) >= time.Duration(w.item.IdleSeconds)*time.Second) {
				if active {
					g.blocked.Store(true)
					continue
				}
				op := "stop"
				if v.state == "prepared" {
					op = "delete"
				}
				tasks = append(tasks, func() error { return worker.step(ctx, v, op) })
			} else if v.state == "prepared" {
				if canStart && !cooling && available <= demand && creating < w.item.MaxCreating && w.item.Enabled {
					starting[key] += w.item.Resources.MemoryMiB
					creating++
					tasks = append(tasks, func() error { return worker.step(ctx, v, "start") })
				}
			} else if !cooling && !active && available <= demand && w.item.Enabled && (g == nil || !g.bound.Load()) {
				tasks = append(tasks, func() error { return worker.step(ctx, v, "run") })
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
			tasks = append(tasks, func() error { return worker.step(ctx, v, op) })
		}
	}
	count := min(target-available, w.item.MaxInstances-len(group), w.item.MaxCreating-creating)
	if len(targets) == 1 && count > 0 {
		count = targets[0].capacity.slots(w.item.Resources, count)
	}
	if b, ok := j.Budgets[w.p.Scope]; len(targets) == 1 && ok && count > 0 {
		used, err := j.ClusterUsage(ctx, w.p.Scope)
		if err != nil {
			return err
		}
		count = min(count, b.Remaining(used, w.item.Resources))
	}
	if !cooling && w.allowed(w.policy) && w.item.Enabled && count > 0 {
		tasks = append(tasks, func() error {
			if len(targets) > 1 {
				if w.item.Kind == "proxmox" {
					gh, err := w.a.observer.Pilot([]int64{w.item.Installation}, []string{"vm-" + w.name})
					if err != nil || gh.VerifyGroup(ctx, w.item.Installation) != nil {
						return errVMRoute
					}
				}
				return w.createPlaced(ctx, targets, group, count)
			}
			if w.item.Kind == "libvirt" {
				return w.createLocal(ctx, count)
			}
			return w.create(ctx, used, count)
		})
	}
	return runPoolTasks(tasks)
}
func runPoolTasks(tasks []func() error) error {
	failures := make([]error, len(tasks))
	var wg sync.WaitGroup
	for i, task := range tasks {
		wg.Go(func() { failures[i] = task() })
	}
	wg.Wait()
	return errors.Join(failures...)
}

func (w *realPool) step(ctx context.Context, v scaleMember, op string) error {
	if w.item.Kind == "libvirt" {
		return w.localStep(ctx, v, op)
	}
	cfg, item, err := boundInstance(ctx, w.a.clones, w.p, w.name, w.item, v.id)
	if err != nil {
		return err
	}
	cfg.beforeWrite = func() error {
		if op == "start" {
			return w.guardNew(ctx)
		}
		if err := w.guard(ctx); err != nil {
			return err
		}
		if op == "stop" && v.busy {
			safe, err := w.interruptedStopAllowed(ctx, v)
			if err != nil || !safe {
				return errVMBusy
			}
			return w.guard(ctx)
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
	var tasks []func() error
	for i := 1; i <= count; i++ {
		task, err := w.prepareProxmox(ctx, used, i)
		if errors.Is(err, errNoVMID) {
			break
		}
		if errors.Is(err, provider.ErrCapacity) && len(tasks) > 0 {
			break
		}
		if err != nil {
			return err
		}
		tasks = append(tasks, func() error { return task(ctx) })
	}
	return runPoolTasks(tasks)
}

var errNoVMID = errors.New("no available VMID")

// No write is issued until the live preview matches this target's approval.
func (w *realPool) prepareProxmox(ctx context.Context, used map[int]bool, count int) (func(context.Context) error, error) {
	for id := w.item.VMID; id <= w.item.LastVMID(); id++ {
		if used[id] {
			continue
		}
		if err := w.guard(ctx); err != nil {
			return nil, err
		}
		cfg := w.p.plan(w.item)
		cfg.Target.VMID = id
		cfg.Pilot.InstanceID = "vm-" + strings.ToLower(rand.Text())
		c, err := w.p.client(w.m.data)
		if err != nil {
			return nil, err
		}
		plan, err := c.Preview(ctx, cfg.Target, cfg.Pilot)
		c.Close()
		used[id] = true
		if errors.Is(err, provider.ErrConflict) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if plan.PoolApproval(w.item.InstanceID) != w.item.Approval {
			return nil, errVMConflict
		}
		if plan.AvailableBytes-(int64(plan.Target.ReserveGiB)<<30) < int64(count)*plan.Target.DiskGiB<<30 {
			return nil, provider.ErrCapacity
		}
		return func(work context.Context) error { return w.clone(work, cfg, plan.Approval()) }, nil
	}
	return nil, errNoVMID
}

func (w *realPool) clone(ctx context.Context, cfg pveConfig, approval string) error {
	cfg.automaticPool = &w.item
	cfg.beforeWrite = func() error { return w.guardNew(ctx) }
	c, err := w.p.client(w.m.data)
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = executePilot(ctx, *w.a.clones, c, cfg, w.m.data, "clone", approval, w.name, int64(w.revision), time.Duration(w.item.CloneSeconds)*time.Second)
	return err
}

// Hold a cluster's admission order across an entire pass. Different clusters
// progress independently, and starts within one pool can still run in parallel.
func (m *managedServer) scaleGroups(a *managedRuntime) map[string][]realPool {
	groups := map[string][]realPool{}
	scopes := placementScopes(m.config.Pools)
	busy := map[string]bool{}
	recovering := map[string]bool{}
	for name, h := range m.config.Pools {
		item := h[len(h)-1]
		if !item.ManagedVM() {
			continue
		}
		scope := scopes[item.Connection.ClusterScope]
		if m.scaling[name] {
			busy[scope] = true
		}
		if _, ok := m.recovery[name]; ok {
			recovering[scope] = true
		}
	}
	for name, h := range m.config.Pools {
		item := h[len(h)-1]
		scope := scopes[item.Connection.ClusterScope]
		p := m.config.Providers[item.Connection.ID]
		if !item.ManagedVM() || busy[scope] || time.Now().Before(m.retries[name].after) {
			continue
		}
		if recovering[scope] {
			if _, ok := m.recovery[name]; !ok {
				continue
			}
		} else if !item.Automatic || !m.config.matchesTargets(item) || (!item.Enabled && !item.Draining) {
			continue
		}
		groups[scope] = append(groups[scope], realPool{m: m, a: a, p: p, item: item, name: name, revision: len(h)})
	}
	for _, g := range groups {
		sort.Slice(g, func(i, j int) bool {
			if g[i].item.Priority != g[j].item.Priority {
				return g[i].item.Priority > g[j].item.Priority
			}
			return g[i].name < g[j].name
		})
	}
	return groups
}

type poolRetry struct {
	delay time.Duration
	after time.Time
}

func (m *managedServer) recordRetry(name string, failed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !failed {
		delete(m.retries, name)
		return
	}
	if m.retries == nil {
		m.retries = map[string]poolRetry{}
	}
	delay := min(time.Minute, max(5*time.Second, 2*m.retries[name].delay))
	m.retries[name] = poolRetry{delay: delay, after: time.Now().Add(delay)}
}
