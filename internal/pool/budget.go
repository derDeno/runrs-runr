package pool

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"

	"github.com/derDeno/runrs-runr/internal/provider"
)

// Budget is the allocation dedicated to managed VMs in a cluster. Each
// instance holds one address until deletion has been confirmed.
type Budget struct {
	Instances, Creating, CPUs, MemoryMiB, DiskGiB, IPs int
}

func (b Budget) valid() bool {
	return b.Instances > 0 && b.Instances <= 10000 && b.Creating > 0 && b.Creating <= min(b.Instances, 64) && b.CPUs > 0 && b.MemoryMiB > 0 && b.DiskGiB > 0 && b.IPs > 0
}

func (b Budget) fits(used Budget, r provider.Resources) bool {
	return used.Instances < b.Instances && used.Creating < b.Creating && used.IPs < b.IPs &&
		r.CPUs <= b.CPUs-used.CPUs && r.MemoryMiB <= b.MemoryMiB-used.MemoryMiB && r.DiskGiB <= b.DiskGiB-used.DiskGiB
}

func (b *Budget) add(r provider.Resources, creating bool) {
	b.Instances++
	if creating {
		b.Creating++
	}
	b.IPs++
	b.CPUs += r.CPUs
	b.MemoryMiB += r.MemoryMiB
	b.DiskGiB += r.DiskGiB
}

func creating(state string) bool {
	switch state {
	case "cloning", "configuring", "unknown", "quarantined":
		return true
	}
	return false
}

// Recheck inside the same transaction that persists the clone intent. Aliases
// of one cluster share all limits, including limits on disabled pools.
func (c Clones) admit(ctx context.Context, tx *sql.Tx, name string) error {
	cfg, _ := c.Catalog.Current(name)
	rows, err := tx.QueryContext(ctx, `SELECT pool_id,pool_revision,state,cluster_scope FROM vm_instances
 WHERE state!='deleted' AND (cluster_scope=? OR pool_id=?)`, cfg.Connection.ClusterScope, name)
	if err != nil {
		return err
	}
	defer rows.Close()
	var used, local Budget
	for rows.Next() {
		var id, state, scope string
		var rev int64
		if err := rows.Scan(&id, &rev, &state, &scope); err != nil {
			return err
		}
		old, ok := c.Catalog.Revision(id, rev)
		if !ok || old.Connection.ClusterScope != scope {
			return provider.ErrConflict
		}
		if id == name {
			local.add(old.Resources, creating(state))
		}
		if scope == cfg.Connection.ClusterScope {
			if old.Kind != "simulation" {
				return provider.ErrConflict
			}
			used.add(old.Resources, creating(state))
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if local.Instances >= cfg.MaxInstances || local.Creating >= cfg.MaxCreating {
		return provider.ErrCapacity
	}
	for _, history := range c.Catalog {
		other := history[len(history)-1]
		if other.Connection.ClusterScope == cfg.Connection.ClusterScope && other.Budget != (Budget{}) && !other.Budget.fits(used, cfg.Resources) {
			return provider.ErrCapacity
		}
	}
	return nil
}

// Apply the live pool's limits in the transaction that claims the VMID.
// Activation/pause revisions may be newer than the runtime's simulation catalog.
func admitAutomatic(ctx context.Context, tx *sql.Tx, job Clone) error {
	cfg := job.AutomaticPool
	s := job.Request.Spec
	id, err := strconv.Atoi(s.Target.ExternalID)
	targetOK := cfg.Kind == "proxmox" && err == nil && strconv.Itoa(id) == s.Target.ExternalID && id >= cfg.VMID && id <= cfg.LastVMID() && s.Storage == cfg.Storage
	if cfg.Kind == "libvirt" {
		targetOK = job.Connection == cfg.Connection && s.Target.ExternalID != "" && job.Request.Identity.InstanceID == "lv-"+s.Target.ExternalID && s.ResourcePool == job.PoolID
	}
	if !targetOK || !cfg.Automatic || !cfg.ValidTargetLimits() || !cfg.Enabled || cfg.Draining ||
		job.Connection.ClusterScope != cfg.Connection.ClusterScope || s.Target.Node != cfg.Node ||
		s.TemplateRevision != cfg.TemplateRevision || s.ResourcePool != cfg.ResourcePool {
		return provider.ErrInvalid
	}
	var total, building int
	if err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER(WHERE state NOT IN ('running','stopped','prepared')
 OR EXISTS(SELECT 1 FROM vm_operations WHERE instance_id=i.instance_id AND action='pilot-start' AND result IS NULL))
 FROM vm_instances i WHERE pool_id=? AND state!='deleted'`, job.PoolID).Scan(&total, &building); err != nil {
		return err
	}
	if total >= cfg.MaxInstances || building >= cfg.MaxCreating {
		return provider.ErrCapacity
	}
	return nil
}

func (b Budget) Valid() bool {
	return b.valid() && b.CPUs <= 1<<24 && b.MemoryMiB <= 1<<40 && b.DiskGiB <= 1<<40 && b.IPs <= 10000
}

func (b Budget) Contains(u Budget) bool {
	return u.Instances <= b.Instances && u.Creating <= b.Creating && u.CPUs <= b.CPUs && u.MemoryMiB <= b.MemoryMiB && u.DiskGiB <= b.DiskGiB && u.IPs <= b.IPs
}

// PlannedResources reconstructs the booked capacity from the immutable, approved plan. This
// includes manual pilots and earlier revisions even after the pool is edited.
func PlannedResources(raw []byte) (provider.Resources, error) {
	var plan struct {
		Machine  struct{ Resources provider.Resources }
		Target   struct{ Cores, MemoryMiB, DiskGiB int }
		Template struct{ Cores, MemoryMiB int }
	}
	if json.Unmarshal(raw, &plan) != nil {
		return provider.Resources{}, provider.ErrConflict
	}
	t := plan.Target
	if m := plan.Machine.Resources; m.CPUs != 0 {
		t.Cores, t.MemoryMiB, t.DiskGiB = m.CPUs, m.MemoryMiB, m.DiskGiB
	}
	if t.Cores == 0 {
		t.Cores = plan.Template.Cores
	}
	if t.MemoryMiB == 0 {
		t.MemoryMiB = plan.Template.MemoryMiB
	}
	if t.Cores <= 0 || t.MemoryMiB <= 0 || t.DiskGiB <= 0 || t.Cores > 1<<24 || t.MemoryMiB > 1<<40 || t.DiskGiB > 1<<40 {
		return provider.Resources{}, provider.ErrConflict
	}
	return provider.Resources{CPUs: t.Cores, MemoryMiB: t.MemoryMiB, DiskGiB: t.DiskGiB}, nil
}

type usageReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func clusterUsage(ctx context.Context, db usageReader, scope string) (Budget, error) {
	var used Budget
	rows, err := db.QueryContext(ctx, `SELECT o.clone_plan,i.state NOT IN ('running','stopped','prepared')
 OR EXISTS(SELECT 1 FROM vm_operations WHERE instance_id=i.instance_id AND action='pilot-start' AND result IS NULL)
 FROM vm_instances i JOIN vm_operations o USING(instance_id,generation)
 WHERE o.action='pilot-clone' AND i.cluster_scope=? AND i.state!='deleted'`, scope)
	if err != nil {
		return used, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var building bool
		if err := rows.Scan(&raw, &building); err != nil {
			return used, err
		}
		r, err := PlannedResources(raw)
		if err != nil {
			return used, err
		}
		used.add(r, building)
	}
	return used, rows.Err()
}

func (c Clones) ClusterUsage(ctx context.Context, scope string) (Budget, error) {
	return clusterUsage(ctx, c.DB, scope)
}

// Remaining bounds speculative provider checks. The transactional claim
// recomputes usage because another start may have taken the last slot.
func (b Budget) Remaining(u Budget, r provider.Resources) int {
	if !b.Valid() || !b.Contains(u) || r.CPUs <= 0 || r.MemoryMiB <= 0 || r.DiskGiB <= 0 {
		return 0
	}
	return min(b.Instances-u.Instances, b.Creating-u.Creating, b.IPs-u.IPs, (b.CPUs-u.CPUs)/r.CPUs, (b.MemoryMiB-u.MemoryMiB)/r.MemoryMiB, (b.DiskGiB-u.DiskGiB)/r.DiskGiB)
}
