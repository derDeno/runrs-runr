package pool

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/simulation"
)

const simulationOwner = "managed-simulation"

type Capacity struct {
	Pool, Provider                                                  string
	Demand, Ready, Building, Waiting, Started, Retired, Quarantined int
	Used                                                            Budget
}

type guest struct {
	vm       provider.Observation
	state    string
	revision int64
	idle     sql.NullInt64
	busy     bool
}

// ScaleSimulation runs serially after reconciliation. Demand contains only
// eligible queues. Omission suppresses all mutations, including warm starts.
func (c Clones) ScaleSimulation(ctx context.Context, demand map[string]int, guard func() error) ([]Capacity, error) {
	var names []string
	for name := range demand {
		cfg, ok := c.Catalog.Current(name)
		if ok && cfg.Kind == "simulation" && cfg.Budget != (Budget{}) {
			names = append(names, name)
		}
	}
	sort.Slice(names, func(i, j int) bool {
		a, _ := c.Catalog.Current(names[i])
		b, _ := c.Catalog.Current(names[j])
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		return names[i] < names[j]
	})
	var reports []Capacity
	var errs []error
	for _, name := range names {
		cfg, _ := c.Catalog.Current(name)
		report := Capacity{Pool: name, Provider: cfg.Connection.ID}
		err := c.scaleOne(ctx, cfg, max(0, demand[name]), guard, &report)
		if err != nil {
			errs = append(errs, err)
		}
		if current, e := c.guests(ctx, name); e != nil {
			errs = append(errs, e)
		} else {
			for _, g := range current {
				old, _ := c.Catalog.Revision(name, g.revision)
				report.Used.add(old.Resources, creating(g.state))
			}
		}
		reports = append(reports, report)
	}
	return reports, errors.Join(errs...)
}

func (c Clones) guests(ctx context.Context, name string) ([]guest, error) {
	rows, err := c.DB.QueryContext(ctx, `SELECT instance_id,owner_id,generation,external_id,node,resource_pool,template_revision,
 coalesce(guest_uuid,''),state,pool_revision,idle_since,consumed_at IS NOT NULL OR EXISTS(
 SELECT 1 FROM reservations WHERE host='vm:'||instance_id AND phase!='closed')
 FROM vm_instances WHERE pool_id=? AND state!='deleted' ORDER BY idle_since IS NOT NULL,idle_since DESC,instance_id`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var guests []guest
	for rows.Next() {
		var g guest
		v := &g.vm
		if err := rows.Scan(&v.Identity.InstanceID, &v.Identity.OwnerID, &v.Identity.Generation, &v.Ref.ExternalID, &v.Ref.Node, &v.ResourcePool, &v.TemplateRevision, &v.UUID, &g.state, &g.revision, &g.idle, &g.busy); err != nil {
			return nil, err
		}
		guests = append(guests, g)
	}
	return guests, rows.Err()
}

func (c Clones) scaleOne(ctx context.Context, cfg Config, queued int, guard func() error, r *Capacity) error {
	name := r.Pool
	rev := int64(len(c.Catalog[name]))
	enabled := cfg.Enabled && !cfg.Draining
	var covered int
	if err := c.DB.QueryRowContext(ctx, `SELECT count(*) FROM reservations WHERE installation=? AND profile=? AND actual_job=0 AND phase NOT IN ('closed','draining','canceling')`, cfg.Installation, "vm-"+name).Scan(&covered); err != nil {
		return err
	}
	target := 0
	if enabled {
		r.Demand = max(0, queued-covered)
		target = min(cfg.MaxInstances, r.Demand+cfg.MinReady)
	}
	guests, err := c.guests(ctx, name)
	if err != nil {
		return err
	}
	var ready []guest
	for _, g := range guests {
		old, ok := c.Catalog.Revision(name, g.revision)
		if !ok {
			return provider.ErrConflict
		}
		if g.state == "quarantined" {
			r.Quarantined++
			continue
		}
		if g.busy || g.vm.Identity.OwnerID != simulationOwner {
			continue
		}
		if g.state == "cloning" {
			if g.revision == rev {
				r.Building++
			}
			continue
		}
		if g.state != "configuring" && g.state != "ready" && g.state != "retiring" {
			continue
		}
		cluster, ok := c.Providers[old.Connection].(*simulation.Cluster)
		if !ok {
			return provider.ErrInvalid
		}
		vm, err := verified(ctx, cluster, g.vm)
		if err != nil {
			if errors.Is(err, provider.ErrConflict) {
				if e := c.transition(ctx, g, "quarantined"); e != nil {
					return e
				}
				r.Quarantined++
			}
			return err
		}
		if err := guard(); err != nil {
			return err
		}
		if g.state == "retiring" || g.revision != rev || !enabled {
			if err := c.retire(ctx, cluster, g, vm); err != nil {
				return err
			}
			r.Retired++
			continue
		}
		if g.state == "configuring" {
			if err := c.prepare(ctx, cluster, g, vm, old.Resources, guard); err != nil {
				return err
			}
			g.state = "ready"
		} else if !vm.Running || vm.Resources != old.Resources {
			return errors.Join(provider.ErrConflict, c.transition(ctx, g, "quarantined"))
		}
		ready = append(ready, g)
	}
	r.Ready = len(ready)
	for index, g := range ready {
		excess := index >= target
		if excess != g.idle.Valid {
			var since any
			if excess {
				since = c.Now().UnixMilli()
			}
			if _, err := c.DB.ExecContext(ctx, "UPDATE vm_instances SET idle_since=? WHERE instance_id=? AND state='ready'", since, g.vm.Identity.InstanceID); err != nil {
				return err
			}
			continue
		}
		if !excess || c.Now().Before(time.UnixMilli(g.idle.Int64).Add(time.Duration(cfg.IdleSeconds)*time.Second)) {
			continue
		}
		cluster := c.Providers[cfg.Connection].(*simulation.Cluster)
		vm, err := verified(ctx, cluster, g.vm)
		if err != nil {
			return err
		}
		if err = guard(); err != nil {
			return err
		}
		if err = c.retire(ctx, cluster, g, vm); err != nil {
			return err
		}
		r.Ready--
		r.Retired++
	}
	r.Waiting = max(0, r.Demand-r.Ready-r.Building)
	if !enabled || r.Ready+r.Building >= target {
		return nil
	}
	cluster, ok := c.Providers[cfg.Connection].(*simulation.Cluster)
	if !ok {
		return provider.ErrInvalid
	}
	inv, err := cluster.Inventory(ctx, provider.Filter{})
	if err != nil || !inv.Complete {
		return errors.Join(err, provider.ErrUnknown)
	}
	// Admission is serialized by the journal. Provider calls can overlap
	// without holding SQLite open. Finish this priority before the next pool.
	count := min(64, cfg.MaxCreating, target-r.Ready-r.Building)
	results := make([]error, count)
	var starts sync.WaitGroup
	for i := range results {
		starts.Go(func() {
			if err := guard(); err != nil {
				results[i] = err
				return
			}
			id := "sim-" + rand.Text()
			job := Clone{PoolID: name, PoolRevision: rev, Connection: cfg.Connection, Request: provider.CreateRequest{
				RequestID: rand.Text(), Identity: provider.Identity{InstanceID: id, OwnerID: simulationOwner, Generation: 1},
				Spec: provider.Spec{Target: provider.InstanceRef{ExternalID: id, Node: cfg.Node}, TemplateRevision: cfg.TemplateRevision, Storage: cfg.Storage, ResourcePool: cfg.ResourcePool}}}
			results[i] = c.Begin(ctx, job)
		})
	}
	starts.Wait()
	var failures []error
	for _, err := range results {
		if err == nil {
			r.Started++
		} else if !errors.Is(err, provider.ErrCapacity) {
			failures = append(failures, err)
		}
	}
	r.Waiting = max(0, r.Waiting-r.Started)
	return errors.Join(failures...)
}

// Only the synchronous simulator is eligible for automatic mutation. A missing
// or ambiguous identity never releases its slot, even after a controller crash.
func verified(ctx context.Context, p *simulation.Cluster, want provider.Observation) (provider.Observation, error) {
	inv, err := p.Inventory(ctx, provider.Filter{})
	if err != nil || !inv.Complete {
		return want, errors.Join(err, provider.ErrUnknown)
	}
	var found bool
	for _, v := range inv.Instances {
		if v.Ref.ExternalID != want.Ref.ExternalID && v.Identity != want.Identity && v.UUID != want.UUID {
			continue
		}
		if found || v.Ref != want.Ref || v.Identity != want.Identity || v.UUID == "" || v.UUID != want.UUID || v.Template || !v.CloneComplete || v.ResourcePool != want.ResourcePool || v.TemplateRevision != want.TemplateRevision {
			return want, provider.ErrConflict
		}
		want = v
		found = true
	}
	if !found {
		return want, provider.ErrConflict
	}
	return want, nil
}

func (c Clones) transition(ctx context.Context, g guest, state string) error {
	res, err := c.DB.ExecContext(ctx, `UPDATE vm_instances SET state=?,last_seen=? WHERE instance_id=? AND generation=? AND owner_id=? AND guest_uuid=? AND state=? AND consumed_at IS NULL AND NOT EXISTS(SELECT 1 FROM reservations WHERE host='vm:'||instance_id AND phase!='closed')`, state, c.Now().UnixMilli(), g.vm.Identity.InstanceID, g.vm.Identity.Generation, simulationOwner, g.vm.UUID, g.state)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return provider.ErrConflict
	}
	return nil
}

func (c Clones) prepare(ctx context.Context, p *simulation.Cluster, g guest, v provider.Observation, res provider.Resources, guard func() error) error {
	req := provider.InstanceRequest{RequestID: rand.Text(), Instance: v}
	if v.Resources != (provider.Resources{}) && v.Resources != res {
		return errors.Join(provider.ErrConflict, c.transition(ctx, g, "quarantined"))
	}
	if v.Resources != res {
		if _, err := p.Configure(ctx, provider.ChangeRequest{InstanceRequest: req, Resources: res}); err != nil {
			return err
		}
		req.Instance.Resources = res
	}
	if !v.Running {
		if err := guard(); err != nil {
			return err
		}
		req.RequestID = rand.Text()
		if _, err := p.Start(ctx, req); err != nil {
			return err
		}
	}
	return c.transition(ctx, g, "ready")
}

func (c Clones) retire(ctx context.Context, p *simulation.Cluster, g guest, v provider.Observation) error {
	if g.state != "retiring" {
		if err := c.transition(ctx, g, "retiring"); err != nil {
			return err
		}
		g.state = "retiring"
	}
	if v.Running {
		if _, err := p.Stop(ctx, provider.InstanceRequest{RequestID: rand.Text(), Instance: v}); err != nil {
			return err
		}
		v.Running = false
	}
	if _, err := p.Delete(ctx, provider.InstanceRequest{RequestID: rand.Text(), Instance: v}); err != nil {
		return err
	}
	return c.transition(ctx, g, "deleted")
}
