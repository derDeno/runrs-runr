package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
)

// One journal entry per VM, committed before PUT and removed only after both
// the exact ACL and the runner token's effective permissions are clear.
type guestAccess struct {
	db       *sql.DB
	acl      proxmox.GuestACL
	provider vmProvider
	plan     proxmox.Preview
}

func (a guestAccess) claim(ctx context.Context) error {
	p := a.plan
	result, err := a.db.ExecContext(ctx, `INSERT INTO vm_guest_access
 (instance_id,request_id,provider_id,provider_revision,manager_id,role_id,vmid,started_at)
 SELECT i.instance_id,o.request_id,?,?,?,?,?,? FROM vm_instances i JOIN vm_operations o USING(instance_id,generation)
 WHERE i.instance_id=? AND i.cluster_scope=? AND i.external_id=? AND i.state='running' AND i.consumed_at IS NULL
 AND o.request_id=? AND o.action='pilot-clone' AND o.result='verified'
 AND NOT EXISTS(SELECT 1 FROM vm_operations WHERE instance_id=i.instance_id AND result IS NULL)
 AND NOT EXISTS(SELECT 1 FROM reservations WHERE host='vm:'||i.instance_id AND phase!='closed')`,
		a.provider.Name, a.provider.Revision, a.provider.ACLTokenID, proxmox.GuestReadRole, p.Target.VMID, time.Now().UnixMilli(),
		p.Pilot.InstanceID, p.Pilot.ClusterScope, strconv.Itoa(p.Target.VMID), p.Approval())
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errVMConflict
	}
	return nil
}

func (a guestAccess) revoke(ctx context.Context) error {
	var started int64
	if err := a.db.QueryRowContext(ctx, "SELECT started_at FROM vm_guest_access WHERE instance_id=? AND request_id=? AND provider_revision=? AND manager_id=? AND vmid=?", a.plan.Pilot.InstanceID, a.plan.Approval(), a.provider.Revision, a.provider.ACLTokenID, a.plan.Target.VMID).Scan(&started); err != nil {
		return err
	}
	if err := a.acl.Revoke(ctx, time.UnixMilli(started)); err != nil {
		return err
	}
	_, err := a.db.ExecContext(ctx, `DELETE FROM vm_guest_access WHERE instance_id=? AND request_id=? AND provider_revision=? AND manager_id=? AND vmid=?`,
		a.plan.Pilot.InstanceID, a.plan.Approval(), a.provider.Revision, a.provider.ACLTokenID, a.plan.Target.VMID)
	return err
}

// Each of the two identity reads gets its own grant. No permission is held
// while waiting for a TCP connection or the guest's TLS handshake.
func (a guestAccess) read(ctx context.Context, c *proxmox.Client, pinned proxmox.Machine, guard func() error) (id bootstrap.Identity, err error) {
	work, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	claimed := false
	defer func() {
		if !claimed {
			return
		}
		clean, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer stop()
		if cleanupErr := a.revoke(clean); cleanupErr != nil {
			id = bootstrap.Identity{}
			err = errors.Join(err, cleanupErr)
		}
	}()
	err = a.acl.Grant(work, func() error {
		if _, err := c.VerifyAction(work, a.plan, pinned, "start"); err != nil {
			return err
		}
		if err := guard(); err != nil {
			return err
		}
		if err := a.claim(work); err != nil {
			return err
		}
		claimed = true
		return nil
	})
	if err != nil {
		return id, err
	}
	return c.GuestIdentity(work, a.plan, pinned)
}

func pendingAccess(ctx context.Context, db *sql.DB, id string) (bool, error) {
	var found bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM vm_guest_access WHERE instance_id=?)", id).Scan(&found)
	return found, err
}

// Recovery is independent of queue demand, pool activation and provider locks.
// A restored journal cannot authorize writes until the restore lock is cleared.
func (m *managedServer) recoverAccess(ctx context.Context, j *pool.Clones) error {
	policy, err := m.policy.Read(ctx)
	if err != nil || policy.ProviderRestoreLock {
		return err
	}
	rows, err := j.DB.QueryContext(ctx, `SELECT a.instance_id,a.request_id,a.provider_id,a.provider_revision,a.manager_id,a.role_id,a.vmid
 FROM vm_guest_access a JOIN vm_instances i USING(instance_id)
 WHERE i.external_id=CAST(a.vmid AS TEXT) AND i.state!='deleted' ORDER BY a.started_at`)
	if err != nil {
		return err
	}
	type record struct {
		id, request, provider, manager, role string
		revision, vmid                       int
	}
	var jobs []record
	for rows.Next() {
		var r record
		if err := rows.Scan(&r.id, &r.request, &r.provider, &r.revision, &r.manager, &r.role, &r.vmid); err != nil {
			rows.Close()
			return err
		}
		jobs = append(jobs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var failures []error
	for _, r := range jobs {
		m.mu.RLock()
		g := m.guests[r.id]
		p := m.config.Providers[r.provider]
		active := g != nil && !g.finished()
		pending, e := pendingAccess(ctx, j.DB, r.id)
		m.mu.RUnlock()
		if e != nil {
			return e
		}
		if active || !pending {
			continue
		}
		if p.Name != r.provider || p.Revision != r.revision || p.ACLTokenID != r.manager || r.role != proxmox.GuestReadRole || r.vmid < p.VMID || r.vmid > max(p.LastVMID, p.VMID) {
			failures = append(failures, errVMConflict)
			continue
		}
		job, err := j.Pilot(ctx, r.id)
		var plan proxmox.Preview
		if err != nil || job.RequestID != r.request || json.Unmarshal(job.Plan, &plan) != nil || plan.Approval() != r.request ||
			plan.Pilot.InstanceID != r.id || plan.Pilot.ClusterScope != p.Scope || plan.Target.VMID != r.vmid {
			failures = append(failures, errVMConflict)
			continue
		}
		if err := m.recoverGrant(ctx, j, p, plan); err != nil {
			m.log.Warn("guest access revocation pending", "instance", r.id, "provider", r.provider, "vmid", r.vmid)
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (m *managedServer) recoverGrant(ctx context.Context, j *pool.Clones, p vmProvider, plan proxmox.Preview) error {
	c, err := p.client(m.data)
	if err != nil {
		return err
	}
	defer c.Close()
	if !c.Matches(plan) {
		return errVMConflict
	}
	manager, err := p.aclClient(m.data)
	if err != nil {
		return err
	}
	defer manager.Close()
	acl, err := proxmox.NewGuestACL(manager, c, plan.Target.VMID)
	if err != nil {
		return err
	}
	return (guestAccess{j.DB, acl, p, plan}).revoke(ctx)
}

func guestAccessGuard(ctx context.Context, operator *control.Store, g *webGuest, installation int64) error {
	state, err := operator.Read(ctx)
	if err != nil {
		return err
	}
	enabled, explicit := state.PilotEnabled[installation]
	if g.blocked.Load() || state.ProviderRestoreLock || state.StartsPaused || state.Installation(installation) != control.Active || explicit && !enabled {
		return errVMConflict
	}
	return ctx.Err()
}
