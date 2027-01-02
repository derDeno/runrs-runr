package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/derDeno/runrs-runr/internal/pool"
)

var errUnchanged = errors.New("Change at least one pool setting or select a different template.")
var errRollout = errors.New("Keep the automatic pool's routing, trust, network and target locations unchanged during a rolling update.")

// A draft is inert until confirmed. Through pins the last revision that
// may have guests on the old plan, even across subsequent pause/resume.
type poolUpdate struct {
	Remaining int
	Draft     *pool.Config `json:",omitempty"`
	Follow    bool
	Through   int
	Initial   int
}

func (c managedConfig) compatibleUpdate(old, next pool.Config) bool {
	if !old.ManagedVM() || !old.Automatic || !next.Automatic || old.TemplateTest || next.TemplateTest ||
		old.Kind != next.Kind || old.Installation != next.Installation || old.RunnerGroupID != next.RunnerGroupID || old.Label != next.Label ||
		old.GuestTrust != next.GuestTrust || old.RepositoryKey != next.RepositoryKey || old.Resources.Network != next.Resources.Network ||
		old.VLAN != next.VLAN || len(old.Alternatives) != len(next.Alternatives) {
		return false
	}
	prior := old.Targets()
	for i, t := range next.Targets() {
		a := prior[i]
		p, q := c.Providers[a.Connection.ID], c.Providers[t.Connection.ID]
		for j, other := range prior {
			if i != j && other.Overlaps(t) {
				return false
			}
		}
		if a.Connection.ClusterScope != t.Connection.ClusterScope || a.Node != t.Node || a.ResourcePool != t.ResourcePool || (a.VMID != t.VMID || a.LastVMID() != t.LastVMID()) && a.Overlaps(t) ||
			p.Endpoint != q.Endpoint || p.CA != q.CA || p.TokenID != q.TokenID || p.Arch != q.Arch || p.RemotePin != q.RemotePin || p.LocalRoot != q.LocalRoot ||
			old.Kind == "proxmox" && a.Storage != t.Storage || p.Manifest != nil && q.Manifest == nil {
			return false
		}
	}
	return true
}

func (c managedConfig) retiring(name, id string) bool {
	n := c.Updates[name].Through
	prev, ok := c.Pools.Revision(name, int64(n))
	return ok && prev.Uses(id)
}

func (m *managedServer) beginUpdate(ctx context.Context, c *managedConfig, name string) error {
	u := c.Updates[name]
	current, ok := c.Pools.Current(name)
	if !ok || !current.Enabled || u.Draft == nil || u.Through != 0 {
		return errVMConflict
	}
	if m.scaling[name] || m.recoveryPending(name) {
		return errVMBusy
	}
	candidate := *u.Draft
	if !c.compatibleUpdate(current, candidate) || !c.matchesTargets(candidate) || !c.matchesTargets(current) {
		return errRollout
	}
	if err := c.routeAllowed(name, candidate); err != nil {
		return err
	}
	a := m.active.Load()
	if a == nil || a.clones == nil || a.observer == nil {
		return errVMConflict
	}
	gh, err := a.observer.Pilot([]int64{candidate.Installation}, []string{"vm-" + name})
	if err != nil || m.externalVMCall(func() error { return gh.VerifyGroup(ctx, candidate.Installation) }) != nil {
		return errVMRoute
	}
	for _, t := range candidate.Targets() {
		p := c.Providers[t.Connection.ID]
		if t.Kind == "libvirt" {
			if _, err := m.checkLocal(ctx, p, name, t.Resources); err != nil {
				return err
			}
			if t.Approval != localApproval(p, t) {
				return errVMConflict
			}
		} else {
			plan, err := m.checkVM(ctx, p, t)
			if err != nil {
				return err
			}
			if plan.Approval() != t.Approval {
				return errVMConflict
			}
		}
	}
	policy, err := m.policy.Read(ctx)
	if err != nil || policy.ProviderRestoreLock || policy.Installation(candidate.Installation) != "active" {
		return errVMConflict
	}
	if enabled, set := policy.PilotEnabled[candidate.Installation]; set && !enabled {
		return errVMConflict
	}
	candidate.Enabled = true
	live, err := members(ctx, a.clones, name)
	if err != nil {
		return errVMConflict
	}
	if len(live) > 0 {
		c.Updates[name] = poolUpdate{Through: len(c.Pools[name]), Initial: len(live)}
	} else {
		delete(c.Updates, name)
	}
	c.Pools[name] = append(c.Pools[name], candidate)
	return nil
}

func (m *managedServer) recoveryPending(name string) bool {
	_, pending := m.recovery[name]
	return pending
}

// Keep old guests bound to the exact approved plan. The new placement
// identifier is used only for grouping inventory at the same location.
func (w realPool) bindPrevious(group []scaleMember) error {
	if w.m == nil {
		return nil
	}
	w.m.mu.RLock()
	defer w.m.mu.RUnlock()
	c := w.m.config
	through := c.Updates[w.name].Through
	if through == 0 {
		return nil
	}
	old, ok := c.Pools.Revision(w.name, int64(through))
	if !ok || !c.compatibleUpdate(old, w.item) {
		return errVMConflict
	}
	targets := w.item.Targets()
	for i, v := range group {
		if v.revision > through {
			continue
		}
		original, ok := c.Pools.Revision(w.name, int64(v.revision))
		if !ok || !original.Enabled || !original.Equal(old) {
			return errVMConflict
		}
		t, ok := original.Target(v.placement)
		if !ok {
			return errVMConflict
		}
		prev := w
		prev.item = t
		prev.p = c.Providers[t.Connection.ID]
		if !prev.p.matches(t) {
			return errVMConflict
		}
		group[i].previous = &prev
		group[i].initial = c.Updates[w.name].Initial
		for k, p := range original.Targets() {
			if p.Connection.ID == t.Connection.ID {
				group[i].placement = targets[k].Connection.ID
				break
			}
		}
	}
	return nil
}

func (m *managedServer) finishUpdate(ctx context.Context, w realPool) error {
	m.mu.RLock()
	updating := m.config.Updates[w.name].Through > 0
	m.mu.RUnlock()
	if !updating {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.config.Updates[w.name].Through == 0 || len(m.config.Pools[w.name]) != w.revision {
		return nil
	}
	next, err := m.copyConfig(m.revision)
	if err != nil {
		return err
	}
	delete(next.Updates, w.name)
	next.InfraRevision++
	return m.savePoolState(ctx, next)
}

func (m *managedServer) savePoolState(ctx context.Context, next managedConfig) error {
	if err := next.validatePools(); err != nil {
		return err
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if _, err = m.db.ExecContext(ctx, "UPDATE managed_config SET body=? WHERE id=1", raw); err != nil {
		return err
	}
	for _, g := range m.guests {
		current, _ := next.Pools.Current(g.pool)
		if !current.Enabled || next.Maintenance[g.node] || next.Updates[g.pool].Through > m.config.Updates[g.pool].Through {
			g.blocked.Store(true)
		}
	}
	m.config = next
	m.revision++
	return nil
}

func samePoolPlan(a, b pool.Config) bool {
	a.Enabled, b.Enabled = false, false
	a.InstanceID, b.InstanceID = "", ""
	a.Approval, b.Approval = "", ""
	a.Alternatives = slices.Clone(a.Alternatives)
	b.Alternatives = slices.Clone(b.Alternatives)
	for i := range a.Alternatives {
		a.Alternatives[i].Approval = ""
	}
	for i := range b.Alternatives {
		b.Alternatives[i].Approval = ""
	}
	return a.Equal(b)
}
