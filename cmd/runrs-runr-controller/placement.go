package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
)

var errPlacement = errors.New("Choose distinct approved targets with matching network, architecture, runner, agent and guest requirements.")

func compatiblePlacement(p, q vmProvider) bool {
	return p.Name != q.Name && p.Kind == q.Kind && p.Arch == q.Arch && p.AgentVersion == q.AgentVersion && p.RunnerVersion == q.RunnerVersion && p.Bridge == q.Bridge && p.VLAN == q.VLAN && reflect.DeepEqual(p.Manifest, q.Manifest)
}

func (c managedConfig) matchesTargets(cfg pool.Config) bool {
	p := c.Providers[cfg.Connection.ID]
	for i, target := range cfg.Targets() {
		q := c.Providers[target.Connection.ID]
		if !q.matches(target) || i > 0 && !compatiblePlacement(p, q) {
			return false
		}
	}
	return true
}

func (m *managedServer) addTargets(ctx context.Context, next *managedConfig, name string, cfg *pool.Config, extra string) error {
	names := strings.Split(extra, ",")
	if !cfg.Automatic || cfg.TemplateTest || len(names) > 7 {
		return errPlacement
	}
	primary := next.Providers[cfg.Connection.ID]
	for _, id := range names {
		p, ok := next.Providers[id]
		if !ok || cfg.Uses(id) || !compatiblePlacement(primary, p) {
			return errPlacement
		}
		t := cfg.Targets()[0]
		t.Connection = provider.Connection{ID: id, ClusterScope: p.Scope}
		t.Node, t.Storage, t.TemplateRevision, t.ProviderRevision, t.ManifestKey = p.Node, p.Storage, p.Digest, p.Revision, p.manifestKey()
		if t.Kind == "proxmox" {
			t.ResourcePool, t.TemplateID, t.VMID, t.VMIDEnd = p.ResourcePool, p.TemplateID, p.VMID, max(p.VMID, p.LastVMID)
		}
		if !t.ValidTargetLimits() || !p.matches(t) {
			return errPlacement
		}
		for _, existing := range cfg.Targets() {
			if existing.Overlaps(t) || existing.Connection.ClusterScope == p.Scope && (t.Kind == "libvirt" || existing.Node == p.Node && existing.Storage == p.Storage) {
				return errPlacement
			}
		}
		if t.Kind == "libvirt" {
			if _, err := m.checkLocal(ctx, p, name, t.Resources); err != nil {
				return err
			}
			t.Approval = localApproval(p, t)
		} else {
			plan, err := m.checkVM(ctx, p, t)
			if err != nil {
				return err
			}
			if plan.Template.Digest != p.Digest {
				return errVMProvider
			}
			t.Approval = plan.Approval()
		}
		cfg.Alternatives = append(cfg.Alternatives, t.Placement())
	}
	return nil
}

func placementFor(ctx context.Context, j *pool.Clones, c pool.Config, id string) (pool.Config, error) {
	var target string
	if err := j.DB.QueryRowContext(ctx, "SELECT placement_id FROM vm_instances WHERE instance_id=?", id).Scan(&target); err != nil {
		return c, errVMConflict
	}
	t, ok := c.Target(target)
	if !ok {
		return c, errVMConflict
	}
	return t, nil
}

func targetMembers(group []scaleMember, id string) []scaleMember {
	var out []scaleMember
	for _, v := range group {
		if v.placement == id || v.placement == "" {
			out = append(out, v)
		}
	}
	return out
}

// All operations after admission use the persisted target, including restart.
func (w realPool) targets(group []scaleMember) ([]realPool, error) {
	for _, v := range group {
		if _, ok := w.item.Target(v.placement); !ok {
			return nil, errVMConflict
		}
	}
	if len(w.item.Alternatives) == 0 {
		return []realPool{w}, nil
	}
	w.m.mu.RLock()
	defer w.m.mu.RUnlock()
	var workers []realPool
	for _, t := range w.item.Targets() {
		x := w
		x.item = t
		x.p = w.m.config.Providers[t.Connection.ID]
		if x.p.Name == "" || x.p.Revision != t.ProviderRevision {
			return nil, errVMConflict
		}
		workers = append(workers, x)
	}
	return workers, nil
}

type placementCandidate struct {
	worker               realPool
	members              []scaleMember
	used                 map[int]bool
	nodeLoad, targetLoad int
	verified             bool
}

// Spread bookings across nodes, then storage targets. Configured order
// breaks ties. Full clusters are excluded before any provider mutation.
func (w realPool) createPlaced(ctx context.Context, workers []realPool, group []scaleMember, count int) error {
	j := w.a.clones
	var choices []*placementCandidate
	remaining := map[string]int{}
	for _, x := range workers {
		p := x.p
		if !p.matches(x.item) {
			return errVMConflict
		}
		if _, ok := remaining[p.Scope]; !ok {
			remaining[p.Scope] = count
			if budget, ok := j.Budgets[p.Scope]; ok {
				used, err := j.ClusterUsage(ctx, p.Scope)
				if err != nil {
					return err
				}
				remaining[p.Scope] = min(count, budget.Remaining(used, x.item.Resources))
			}
		}
		if remaining[p.Scope] <= 0 {
			continue
		}
		c := &placementCandidate{worker: x, used: map[int]bool{}}
		if err := j.DB.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER(WHERE placement_id=?) FROM vm_instances WHERE cluster_scope=? AND node=? AND state!='deleted'`, p.Name, p.Scope, p.Node).Scan(&c.nodeLoad, &c.targetLoad); err != nil {
			return err
		}
		c.members = targetMembers(group, p.Name)
		for _, v := range c.members {
			c.used[v.vmid] = true
		}
		choices = append(choices, c)
	}
	var tasks []func() error
	var failures []error
	reserved := map[[2]string]int{}
	for len(tasks) < count {
		var best *placementCandidate
		for _, c := range choices {
			if remaining[c.worker.p.Scope] <= 0 || c.used == nil {
				continue
			}
			if best == nil || c.nodeLoad < best.nodeLoad || c.nodeLoad == best.nodeLoad && c.targetLoad < best.targetLoad {
				best = c
			}
		}
		if best == nil {
			break
		}
		x := best.worker
		storage := [2]string{x.p.Scope, x.p.Storage}
		limit := 10 * time.Second
		if x.item.Kind == "libvirt" {
			limit = time.Duration(x.item.CloneSeconds) * time.Second
		}
		check, cancel := context.WithTimeout(ctx, limit)
		task, err := best.prepare(check, reserved[storage]+1)
		cancel()
		if err != nil {
			best.used = nil
			failures = append(failures, err)
			continue
		}
		tasks = append(tasks, func() error { return task(ctx) })
		remaining[x.p.Scope]--
		reserved[storage]++
		best.targetLoad++
		for _, c := range choices {
			if c.worker.p.Scope == x.p.Scope && c.worker.p.Node == x.p.Node {
				c.nodeLoad++
			}
		}
	}
	if len(tasks) == 0 {
		return errors.Join(failures...)
	}
	// Never redistribute an attempted write: its response may have been lost.
	return runPoolTasks(tasks)
}

func (c *placementCandidate) prepare(ctx context.Context, count int) (func(context.Context) error, error) {
	w := c.worker
	if err := w.guard(ctx); err != nil {
		return nil, err
	}
	if w.item.Kind == "libvirt" {
		plan, err := w.localPlan(localUUID())
		if err != nil {
			return nil, err
		}
		if err = w.p.storageCall(ctx, plan.Machine, "files", c.members); err != nil {
			return nil, err
		}
		if err = w.p.checkSpace(ctx, plan.Machine, count); err != nil {
			return nil, err
		}
		if !c.verified {
			client, err := w.p.openVM(w.m, plan.Machine)
			if err != nil {
				return nil, err
			}
			if err = client.VerifyTemplate(ctx); err != nil {
				return nil, err
			}
			c.verified = true
		}
		return w.cloneLocalTimed, nil
	}
	return w.prepareProxmox(ctx, c.used, count)
}

// Pools sharing even one target cluster compete for the same resources.
// Join overlapping sets transitively before applying pool priority.
func placementScopes(catalog pool.Catalog) map[string]string {
	parent := map[string]string{}
	root := func(s string) string {
		if _, ok := parent[s]; !ok {
			parent[s] = s
		}
		for parent[s] != s {
			parent[s] = parent[parent[s]]
			s = parent[s]
		}
		return s
	}
	for _, h := range catalog {
		cfg := h[len(h)-1]
		if !cfg.ManagedVM() {
			continue
		}
		a := root(cfg.Connection.ClusterScope)
		for _, p := range cfg.Alternatives {
			b := root(p.Connection.ClusterScope)
			parent[max(a, b)] = min(a, b)
			a = min(a, b)
		}
	}
	for s := range parent {
		parent[s] = root(s)
	}
	return parent
}
