package pool

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
)

// PilotTimes selects immutable phase timestamps from the operation journal for
// vm_instances AS i. Neither heartbeats nor idle_since reset these clocks.
const PilotTimes = `
 coalesce((SELECT min(started_at) FROM vm_operations WHERE instance_id=i.instance_id AND generation=i.generation AND action IN ('clone','pilot-clone')),0),
 coalesce((SELECT max(finished_at) FROM vm_operations WHERE instance_id=i.instance_id AND generation=i.generation AND action IN ('pilot-clone','pilot-configure','pilot-resize') AND result='verified'),0),
 coalesce((SELECT min(finished_at) FROM vm_operations WHERE instance_id=i.instance_id AND generation=i.generation AND action='pilot-start' AND result='verified'),0)`

// Pilot clones share target claims with managed instances. Only an explicit
// operator command may advance one or attach its single native reservation.
type PilotClone struct {
	Created, Prepared, Started int64 `json:"-"`
	Consumed                   bool
	Operation                  *PilotAction `json:",omitempty"`
	Generation                 int64
	InstanceID                 string
	RequestID                  string
	Plan                       json.RawMessage
	Task                       provider.OperationRef
	State                      string
	UUID                       string
	Volume, Digest             string
	Deadline                   time.Time
}

func (c Clones) ClaimPilot(ctx context.Context, job Clone, plan json.RawMessage) error {
	if !json.Valid(plan) || job.Request.Identity.Generation != 1 || !job.Deadline.After(c.Now()) {
		return provider.ErrInvalid
	}
	return c.record(ctx, job, plan)
}

func (c Clones) Pilot(ctx context.Context, instance string) (PilotClone, error) {
	var p PilotClone
	var deadline int64
	var data []byte
	err := c.DB.QueryRowContext(ctx, `SELECT i.consumed_at IS NOT NULL,i.generation,i.instance_id,o.request_id,o.clone_plan,coalesce(o.task_node,''),coalesce(o.task_id,''),
 i.state,coalesce(i.guest_uuid,''),i.deadline,i.pilot_volume,i.pilot_digest, `+PilotTimes+` FROM vm_instances i JOIN vm_operations o USING(instance_id,generation)
 WHERE i.instance_id=? AND o.action='pilot-clone'`, instance).Scan(&p.Consumed, &p.Generation, &p.InstanceID, &p.RequestID, &data, &p.Task.Node, &p.Task.ID, &p.State, &p.UUID, &deadline, &p.Volume, &p.Digest, &p.Created, &p.Prepared, &p.Started)
	p.Plan = data
	p.Deadline = time.UnixMilli(deadline)
	return p, err
}

func (c Clones) SavePilotTask(ctx context.Context, request string, ref provider.OperationRef) error {
	if ref.ID == "" || ref.Node == "" {
		return provider.ErrInvalid
	}
	result, err := c.DB.ExecContext(ctx, `UPDATE vm_operations SET task_node=?,task_id=?
 WHERE request_id=? AND action LIKE 'pilot-%' AND task_id IS NULL AND result IS NULL`, ref.Node, ref.ID, request)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return provider.ErrConflict
	}
	return nil
}

// FinishLocalClone records a synchronous local copy without inventing a provider task.
func (c Clones) FinishLocalClone(ctx context.Context, p PilotClone, uuid, providerID string, managed bool) error {
	state := "cloned"
	if managed {
		state = "prepared"
	}
	if p.Task.ID != "" || p.Volume == "" || p.Digest == "" || uuid == "" || p.Generation != 1 {
		return provider.ErrInvalid
	}
	var valid bool
	if err := c.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM vm_instances JOIN vm_operations USING(instance_id,generation) WHERE provider_id=? AND instance_id=? AND external_id=? AND state='cloning' AND action='pilot-clone' AND request_id=? AND result IS NULL AND task_id IS NULL)`, providerID, p.InstanceID, uuid, p.RequestID).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return provider.ErrConflict
	}
	return c.finish(ctx, pending{requestID: p.RequestID, volume: p.Volume, digest: p.Digest, expected: provider.Observation{Identity: provider.Identity{InstanceID: p.InstanceID, Generation: 1}}}, state, uuid)
}

func (c Clones) FinishPilot(ctx context.Context, p PilotClone, state, uuid string) error {
	switch state {
	case "cloned":
		if uuid == "" || p.Task.ID == "" || p.Volume == "" || p.Digest == "" {
			return provider.ErrInvalid
		}
	case "quarantined", "unknown":
		if uuid != "" {
			return provider.ErrInvalid
		}
	default:
		return provider.ErrInvalid
	}
	return c.finish(ctx, pending{requestID: p.RequestID, volume: p.Volume, digest: p.Digest, expected: provider.Observation{
		Identity: provider.Identity{InstanceID: p.InstanceID, Generation: 1},
	}}, state, uuid)
}

type PilotAction struct {
	ID, Action string
	Task       provider.OperationRef
	Deadline   time.Time
}

func (c Clones) PendingPilot(ctx context.Context, p PilotClone, limits provider.Lifecycle) (*PilotAction, error) {
	var a PilotAction
	var started int64
	err := c.DB.QueryRowContext(ctx, `SELECT request_id,action,coalesce(task_node,''),coalesce(task_id,''),started_at
 FROM vm_operations WHERE instance_id=? AND action LIKE 'pilot-%' AND action!='pilot-clone' AND result IS NULL`, p.InstanceID).Scan(&a.ID, &a.Action, &a.Task.Node, &a.Task.ID, &started)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a.Action = strings.TrimPrefix(a.Action, "pilot-")
	a.Deadline = time.UnixMilli(started).Add(limits.ActionTimeout(a.Action))
	return &a, nil
}

// The partial unique index serializes all operations on one guest.
// The last verified state remains intact until the outcome is known.
func (c Clones) BeginPilotAction(ctx context.Context, p PilotClone, action string, limits provider.Lifecycle) (string, error) {
	request := rand.Text()
	now := c.Now().UnixMilli()
	digest := sha256.Sum256([]byte(strings.Join([]string{p.RequestID, action, p.UUID, p.Volume, p.Digest}, "\x00")))
	tx, err := c.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	// Use the approved plan. Activation and pause can append revisions
	// without rebuilding the in-memory simulation catalog.
	if action == "start" {
		if deadline, _ := limits.AdmissionDeadline(p.State, p.Created, p.Prepared, p.Started); deadline != 0 && c.Now().UnixMilli() >= deadline {
			return "", provider.ErrConflict
		}
	}
	if action == "start" && len(c.Budgets) > 0 {
		var scope string
		if err := tx.QueryRowContext(ctx, "SELECT cluster_scope FROM vm_instances WHERE instance_id=?", p.InstanceID).Scan(&scope); err != nil {
			return "", err
		}
		if b, ok := c.Budgets[scope]; ok {
			used, err := clusterUsage(ctx, tx, scope)
			if err != nil {
				return "", err
			}
			if used.Creating >= b.Creating || !b.Contains(used) {
				return "", provider.ErrCapacity
			}
		}
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO vm_operations
 (request_id,instance_id,generation,action,parameter_hash,started_at,next_check,attempts)
 SELECT ?,instance_id,generation,?,?,?, ?,1 FROM vm_instances
 WHERE instance_id=? AND state=? AND guest_uuid=? AND pilot_volume=? AND pilot_digest=? AND generation=1 AND NOT EXISTS (SELECT 1 FROM vm_guest_access WHERE instance_id=vm_instances.instance_id)`,
		request, "pilot-"+action, digest[:], now, now, p.InstanceID, p.State, p.UUID, p.Volume, p.Digest)
	if err != nil {
		return "", err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return "", provider.ErrConflict
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return request, nil
}

func (c Clones) CompletePilotAction(ctx context.Context, p PilotClone, a PilotAction, state, digest, result string) error {
	tx, err := c.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	op, err := tx.ExecContext(ctx, `UPDATE vm_operations SET result=?,finished_at=?,next_check=NULL WHERE request_id=? AND instance_id=? AND action=? AND result IS NULL`, result, c.Now().UnixMilli(), a.ID, p.InstanceID, "pilot-"+a.Action)
	if err != nil {
		return err
	}
	if n, err := op.RowsAffected(); err != nil || n != 1 {
		return provider.ErrConflict
	}
	desired := "stopped"
	if state == "running" || state == "deleted" {
		desired = state
	}
	vm, err := tx.ExecContext(ctx, `UPDATE vm_instances SET state=?,desired_state=?,pilot_digest=?,last_seen=? WHERE instance_id=? AND state=? AND guest_uuid=? AND pilot_digest=?`,
		state, desired, digest, c.Now().UnixMilli(), p.InstanceID, p.State, p.UUID, p.Digest)
	if err != nil {
		return err
	}
	if n, err := vm.RowsAffected(); err != nil || n != 1 {
		return provider.ErrConflict
	}
	return tx.Commit()
}
