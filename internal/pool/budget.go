package pool

import (
	"context"
	"database/sql"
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
	if err != nil || strconv.Itoa(id) != s.Target.ExternalID || !cfg.Automatic || !cfg.ValidLimits() ||
		cfg.Kind != "proxmox" || !cfg.Enabled || cfg.Draining || id < cfg.VMID || id > cfg.LastVMID() ||
		job.Connection.ClusterScope != cfg.Connection.ClusterScope || s.Target.Node != cfg.Node || s.Storage != cfg.Storage ||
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
