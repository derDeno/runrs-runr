// Package pool manages VM provisioning independently of job reservations.
package pool

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
)

type Clones struct {
	Budgets   map[string]Budget
	DB        *sql.DB
	Providers provider.Registry
	Now       func() time.Time
	Catalog   Catalog
}

type Clone struct {
	AutomaticPool *Config
	Connection    provider.Connection
	PoolID        string
	PoolRevision  int64
	Deadline      time.Time
	Request       provider.CreateRequest
}

// Begin commits the target claim and write intent together. Only the caller
// that created the journal entry may submit the clone, even after a timeout.
func (c Clones) Begin(ctx context.Context, job Clone) error {
	p, err := c.Providers.Lookup(job.Connection)
	if err != nil {
		return err
	}
	r := job.Request
	id, s := r.Identity, r.Spec
	cfg, ok := c.Catalog.Current(job.PoolID)
	if !ok || cfg.Kind != "simulation" || !cfg.Enabled || cfg.Draining || job.PoolRevision != int64(len(c.Catalog[job.PoolID])) ||
		cfg.Storage != s.Storage || !cfg.matches(job.Connection, s.Target.Node, s.TemplateRevision, s.ResourcePool) {
		return provider.ErrInvalid
	}
	if limit := c.Now().Add(time.Duration(cfg.CloneSeconds) * time.Second); job.Deadline.IsZero() || limit.Before(job.Deadline) {
		job.Deadline = limit
	}
	if job.PoolID == "" || job.PoolRevision <= 0 || !job.Deadline.After(c.Now()) ||
		r.RequestID == "" || id.InstanceID == "" || id.OwnerID == "" || id.Generation <= 0 ||
		s.Target.ExternalID == "" || s.Target.Node == "" || s.TemplateRevision == "" || s.ResourcePool == "" {
		return provider.ErrInvalid
	}
	plan, err := p.Validate(ctx, s)
	if err != nil {
		return err
	}
	if len(plan.MissingPermissions) > 0 {
		return provider.ErrPermission
	}
	if plan.Spec != s || len(plan.Restrictions) > 0 {
		return provider.ErrInvalid
	}
	if err := c.record(ctx, job, nil); err != nil {
		return err
	}
	op, callErr := p.Create(ctx, r)
	if op.Task != nil {
		_, err = c.DB.ExecContext(ctx, "UPDATE vm_operations SET task_node=?, task_id=? WHERE request_id=? AND result IS NULL", op.Task.Node, op.Task.ID, r.RequestID)
		if err != nil {
			return errors.Join(callErr, err)
		}
	}
	if callErr != nil {
		_, err = c.DB.ExecContext(ctx, "UPDATE vm_instances SET state='unknown' WHERE instance_id=? AND state='cloning'", id.InstanceID)
		return errors.Join(callErr, err)
	}
	return nil
}

func (c Clones) record(ctx context.Context, job Clone, plan []byte) error {
	r := job.Request
	s, id := r.Spec, r.Identity
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	action, desired := "clone", "ready"
	if plan != nil {
		action, desired, data = "pilot-clone", "stopped", plan
	}
	digest := sha256.Sum256(data)
	tx, err := c.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if plan != nil {
		if b, ok := c.Budgets[job.Connection.ClusterScope]; ok {
			used, err := clusterUsage(ctx, tx, job.Connection.ClusterScope)
			if err != nil {
				return err
			}
			resources, err := PlannedResources(plan)
			if err != nil {
				return err
			}
			if !b.fits(used, resources) {
				return provider.ErrCapacity
			}
		}
	}
	if job.AutomaticPool != nil {
		if plan == nil {
			return provider.ErrInvalid
		}
		if err := admitAutomatic(ctx, tx, job); err != nil {
			return err
		}
	} else if plan == nil {
		if err := c.admit(ctx, tx, job.PoolID); err != nil {
			return err
		}
	}
	placement := ""
	if job.AutomaticPool != nil {
		placement = job.AutomaticPool.Connection.ID
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO vm_instances
 (instance_id,provider_id,cluster_scope,external_id,node,resource_pool,pool_id,pool_revision,
 template_revision,generation,owner_id,state,desired_state,deadline,placement_id)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,'cloning',?,?,?)`,
		id.InstanceID, job.Connection.ID, job.Connection.ClusterScope, s.Target.ExternalID, s.Target.Node,
		s.ResourcePool, job.PoolID, job.PoolRevision, s.TemplateRevision, id.Generation, id.OwnerID, desired, job.Deadline.UnixMilli(), placement)
	if err != nil {
		return err
	}
	if cfg := job.AutomaticPool; cfg != nil && cfg.ManifestKey != "" {
		if _, err = tx.ExecContext(ctx, "UPDATE vm_instances SET manifest_key=?,template_test=? WHERE instance_id=?", cfg.ManifestKey, cfg.TemplateTest, id.InstanceID); err != nil {
			return err
		}
	}
	now := c.Now().UnixMilli()
	_, err = tx.ExecContext(ctx, `INSERT INTO vm_operations
 (request_id,instance_id,generation,action,parameter_hash,started_at,next_check,attempts,clone_plan)
 VALUES(?,?,?,?,?,?,?,1,?)`, r.RequestID, id.InstanceID, id.Generation, action, digest[:], now, now, plan)
	if err != nil {
		return err
	}
	return tx.Commit()
}

type pending struct {
	volume, digest string
	poolID         string
	revision       int64
	connection     provider.Connection
	requestID      string
	task           provider.OperationRef
	expected       provider.Observation
	deadline       int64
}

// Reconcile reads outstanding intents, including those with no saved response.
// Run serially with Begin. Release the single SQLite connection before I/O.
func (c Clones) Reconcile(ctx context.Context) error {
	rows, err := c.DB.QueryContext(ctx, `SELECT i.provider_id,i.cluster_scope,i.instance_id,i.owner_id,i.generation,
 i.external_id,i.node,i.resource_pool,i.template_revision,i.deadline,i.pool_id,i.pool_revision,
 o.request_id,coalesce(o.task_node,''),coalesce(o.task_id,'')
 FROM vm_instances i JOIN vm_operations o USING(instance_id,generation)
 WHERE o.action='clone' AND o.result IS NULL AND i.state IN ('cloning','unknown')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var jobs []pending
	for rows.Next() {
		var j pending
		v := &j.expected
		if err := rows.Scan(&j.connection.ID, &j.connection.ClusterScope, &v.Identity.InstanceID, &v.Identity.OwnerID, &v.Identity.Generation,
			&v.Ref.ExternalID, &v.Ref.Node, &v.ResourcePool, &v.TemplateRevision, &j.deadline, &j.poolID, &j.revision,
			&j.requestID, &j.task.Node, &j.task.ID); err != nil {
			return err
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var errs []error
	for _, j := range jobs {
		vm, err := c.observe(ctx, j)
		state := "configuring"
		if err != nil {
			state = "unknown"
			if errors.Is(err, provider.ErrConflict) || c.Now().UnixMilli() >= j.deadline {
				state = "quarantined"
			}
			errs = append(errs, err)
		}
		if err := c.finish(ctx, j, state, vm.UUID); err != nil {
			return errors.Join(append(errs, err)...)
		}
	}
	return errors.Join(errs...)
}

func (c Clones) observe(ctx context.Context, j pending) (provider.Observation, error) {
	var empty provider.Observation
	cfg, ok := c.Catalog.Revision(j.poolID, j.revision)
	v := j.expected
	if !ok || !cfg.Enabled || !cfg.matches(j.connection, v.Ref.Node, v.TemplateRevision, v.ResourcePool) {
		return empty, provider.ErrConflict
	}
	p, err := c.Providers.Lookup(j.connection)
	if err != nil {
		return empty, err
	}
	if j.task.ID != "" {
		status, err := p.Task(ctx, j.task)
		if err != nil {
			return empty, err
		}
		if !status.Done {
			return empty, provider.ErrUnknown
		}
		if !status.Success {
			return empty, provider.ErrConflict
		}
	}
	inv, err := p.Inventory(ctx, provider.Filter{})
	if err != nil {
		return empty, err
	}
	if !inv.Complete {
		return empty, provider.ErrUnknown
	}
	want := j.expected
	found := false
	for _, v := range inv.Instances {
		if v.Ref.ExternalID != want.Ref.ExternalID && v.Identity != want.Identity {
			continue
		}
		if found || v.Ref != want.Ref || v.Identity != want.Identity || v.Template ||
			v.ResourcePool != want.ResourcePool || v.TemplateRevision != want.TemplateRevision || v.Running {
			return empty, provider.ErrConflict
		}
		found = true
		want.Resources = v.Resources
		want.UUID = v.UUID
		want.CloneComplete = v.CloneComplete
	}
	if !found || want.UUID == "" || !want.CloneComplete {
		return empty, provider.ErrUnknown
	}
	for _, v := range inv.Instances {
		if v.Ref != want.Ref && v.UUID == want.UUID {
			return empty, provider.ErrConflict
		}
	}
	vm, err := p.Inspect(ctx, want.Ref)
	if err != nil {
		return empty, err
	}
	if vm != want {
		return empty, provider.ErrConflict
	}
	return vm, nil
}

func (c Clones) finish(ctx context.Context, j pending, state, uuid string) error {
	tx, err := c.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var seen any
	if uuid != "" {
		seen = c.Now().UnixMilli()
	}
	res, err := tx.ExecContext(ctx, `UPDATE vm_instances SET state=?,guest_uuid=nullif(?,''),last_seen=?,pilot_volume=?,pilot_digest=?
 WHERE instance_id=? AND generation=? AND state IN ('cloning','unknown')`,
		state, uuid, seen, j.volume, j.digest, j.expected.Identity.InstanceID, j.expected.Identity.Generation)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return provider.ErrConflict
	}
	if state != "unknown" {
		result := "verified"
		if state == "quarantined" {
			result = "quarantined"
		}
		res, err = tx.ExecContext(ctx, `UPDATE vm_operations SET result=?,finished_at=?,next_check=NULL
			WHERE request_id=? AND instance_id=? AND generation=? AND result IS NULL`,
			result, c.Now().UnixMilli(), j.requestID, j.expected.Identity.InstanceID, j.expected.Identity.Generation)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return provider.ErrConflict
		}
	}
	return tx.Commit()
}
