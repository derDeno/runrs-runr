package main

import (
	"context"
	"database/sql"
	"errors"
	"net/url"

	"path/filepath"
	"sync"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

func (w *realPool) createLocal(ctx context.Context, count int) error {
	// Reject changed templates before reserving any slots in this batch.
	// Each copy independently verifies its input again while streaming.
	plan, err := w.localPlan(localUUID())
	if err != nil {
		return err
	}
	client, err := w.p.openVM(w.m, plan.Machine)
	if err != nil {
		return err
	}
	if err = client.VerifyTemplate(ctx); err != nil {
		return err
	}
	if plan.Machine.Resources.ReserveGiB > 0 {
		if err := w.p.checkSpace(ctx, plan.Machine, count); err != nil {
			return err
		}
	}
	var wg sync.WaitGroup
	errs := make([]error, count)
	for i := range count {
		wg.Go(func() {
			errs[i] = w.cloneLocalTimed(ctx)
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (w *realPool) cloneLocalTimed(ctx context.Context) error {
	work, cancel := context.WithTimeout(ctx, time.Duration(w.item.CloneSeconds)*time.Second)
	defer cancel()
	return w.cloneLocal(work)
}

func (w *realPool) cloneLocal(ctx context.Context) error {
	if !w.item.Enabled || !w.item.Automatic {
		return errVMConflict
	}
	plan, err := w.localPlan(localUUID())
	if err != nil {
		return err
	}
	if err = w.guardNew(ctx); err != nil {
		return err
	}
	if err = w.p.storageCall(ctx, plan.Machine, "mkdir", nil); err != nil {
		return err
	}
	c, err := w.p.openVM(w.m, plan.Machine)
	if err != nil {
		return err
	}
	_, err = plan.operate(ctx, c, *w.a.clones, w.m.data, "clone", w)
	return err
}

// Resolve a UUID only from a durable claim. A provider edit or a move to
// another root must never redirect an existing operation.
func (w *realPool) boundLocal(ctx context.Context, v scaleMember) (kvmPlan, localVM, error) {
	plan, err := w.localPlan(v.external)
	if err != nil {
		return plan, nil, err
	}
	var valid bool
	err = w.a.clones.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM vm_instances i JOIN vm_operations o USING(instance_id,generation)
 WHERE i.instance_id=? AND i.pool_id=? AND i.provider_id=? AND i.cluster_scope=? AND i.external_id=? AND i.node=? AND i.resource_pool=? AND i.template_revision=? AND i.owner_id=? AND i.generation=1 AND o.action='pilot-clone' AND o.request_id=?)`,
		v.id, w.name, w.p.Name, w.p.Scope, v.external, w.p.Node, w.name, w.p.Digest, "lv-"+plan.approval(), plan.approval()).Scan(&valid)
	if err != nil || !valid || v.id != "lv-"+v.external {
		return plan, nil, errVMConflict
	}
	c, err := w.p.openVM(w.m, plan.Machine)
	return plan, c, err
}

func (w *realPool) localStep(ctx context.Context, v scaleMember, op string) error {
	plan, c, err := w.boundLocal(ctx, v)
	if err != nil {
		return err
	}
	if op == "run" && w.m.registry != nil {
		prior, e := w.m.registry.PreviousGuest(ctx, v.id, 1)
		if e == nil {
			if prior.PlanID != plan.approval() || prior.UUID != v.external {
				return provider.ErrConflict
			}
			// Never rebind a guest after a controller restart.
			op = "stop"
		} else if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
	}
	if op == "status" && v.state == "cloning" {
		job, e := w.a.clones.Pilot(ctx, v.id)
		if e != nil {
			return e
		}
		if !w.a.clones.Now().Before(job.Deadline) {
			if e := w.a.clones.FinishPilot(ctx, job, "quarantined", ""); e != nil {
				return e
			}
			return provider.ErrUnknown
		}
		// Only an already committed RAW copy can finish this recorded intent.
		op = "confirm-copy"
	}
	if op == "status" {
		job, err := w.a.clones.Pilot(ctx, v.id)
		if err != nil {
			return err
		}
		pending, err := w.a.clones.PendingPilot(ctx, job, w.item.Lifecycle)
		if err == nil && pending != nil && !w.a.clones.Now().Before(pending.Deadline) {
			if e := w.a.clones.CompletePilotAction(ctx, job, *pending, "quarantined", job.Digest, "quarantined"); e != nil {
				return e
			}
			return provider.ErrUnknown
		}
		if err != nil || pending == nil || (pending.Action != "start" && pending.Action != "stop") {
			return provider.ErrUnknown
		}
		op = pending.Action
	}
	if op == "stop" {
		if v.busy {
			safe, err := w.interruptedStopAllowed(ctx, v)
			if err != nil || !safe {
				return errVMBusy
			}
		} else {
			var busy bool
			if err = w.a.clones.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM reservations WHERE host=? AND phase!='closed')", "vm:"+v.id).Scan(&busy); err != nil || busy {
				return errVMBusy
			}
		}
	}
	_, err = plan.operate(ctx, c, *w.a.clones, w.m.data, op, w)
	if err == nil && op == "delete" {
		w.m.mu.Lock()
		delete(w.m.guests, v.id)
		w.m.mu.Unlock()
	}
	return err
}

func (w *realPool) localSession(ctx context.Context, p kvmPlan, job pool.PilotClone, r provider.InstanceRequest, action string) error {
	m, a := w.m, w.a
	c, err := w.p.openVM(m, p.Machine)
	if err != nil {
		return err
	}
	n := p.Native
	gh, err := a.observer.Pilot([]int64{n.InstallationID}, []string{n.Profile})
	if err != nil {
		return err
	}
	if action == "reconcile" {
		pilot, err := scheduler.NewGuestPilot(a.clones.DB, m.policy, gh, n, host.GuestBinding{InstanceID: job.InstanceID, Generation: 1}, nil)
		if err != nil {
			return err
		}
		return pilot.ReconcileStopped(ctx)
	}
	if err = w.guard(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if g := m.guests[job.InstanceID]; m.config.Maintenance[w.p.nodeKey()] || g != nil || !w.item.Enabled || len(m.config.Pools[w.name]) != w.revision {
		return errVMBusy
	}
	if _, err = m.registry.PreviousGuest(ctx, job.InstanceID, 1); !errors.Is(err, sql.ErrNoRows) {
		return errVMConflict
	}
	origin, err := url.Parse(m.config.AgentOrigin)
	if err != nil || origin.Hostname() == "" {
		return errVMConflict
	}
	ca, err := host.ManagedAuthority(m.config.CACert, m.config.CAKey)
	if err != nil {
		return err
	}
	cert, err := ca.ServerTLS(origin.Hostname()).GetCertificate(nil)
	if err != nil {
		return err
	}
	n.Cache = m.config.guestCache(w.name)
	cfg := nativeConfig{Native: n, Bootstrap: bootstrapConfig{Listen: ":9443"}}
	bg, cancel := context.WithTimeout(m.ctx, 6*time.Hour)
	g := &webGuest{node: w.p.nodeKey(), limits: w.item.Lifecycle, check: w.p.checkFor(w.item), local: true, pool: w.name, id: job.InstanceID, listener: &m.guestPort, done: make(chan struct{}), cancel: cancel}
	g.progress.Store("Waiting for guest")
	if m.guests == nil {
		m.guests = map[string]*webGuest{}
	}
	m.guests[job.InstanceID] = g
	verify := func(ctx context.Context) error {
		if err := guestAccessGuard(ctx, m.policy, g, n.InstallationID); err != nil {
			return err
		}
		v, err := c.Inspect(ctx, r.Instance.Ref)
		if err != nil || v != r.Instance {
			return errVMConflict
		}
		return nil
	}
	checks := guestChecks{mac: func(ctx context.Context) (string, error) { return c.GuestMAC(ctx, r) }, identity: func(ctx context.Context) (bootstrap.Identity, error) { return c.Identity(ctx, r) }, running: verify,
		locked: func(ctx context.Context) (bool, error) { err := verify(ctx); return err == nil, err }}
	go func() {
		defer close(g.done)
		defer cancel()
		if err := serveBoundGuest(bg, *a.clones, job, cfg, m.data, *cert, a.observer, m.policy, gh, g, checks); err != nil {
			g.progress.Store("Guest session ended. Check the VM and registration.")
		} else {
			g.progress.Store("Guest session complete")
		}
	}()
	return nil
}

func (w realPool) inspectLocalGroup(ctx context.Context, review bool, group []scaleMember) ([]recoveryEntry, bool) {
	fail := func(reason string) ([]recoveryEntry, bool) {
		return []recoveryEntry{{Pool: w.name, Reason: reason}}, false
	}
	if w.a == nil || w.a.clones == nil || !w.p.validKVM() {
		return fail("Inventory unavailable")
	}
	cfg, e := w.p.localMachine(w.name, localUUID(), w.item.Resources)
	dir := cfg.Directory
	if e != nil || w.p.storageCall(ctx, cfg, "files", group) != nil {
		return fail("Inventory unavailable")
	}
	var out []recoveryEntry
	for _, v := range group {
		worker := &w
		if v.previous != nil {
			worker = v.previous
		}
		plan, c, err := worker.boundLocal(ctx, v)
		if err != nil || v.failed {
			return fail("Identity mismatch")
		}
		job, err := w.a.clones.Pilot(ctx, v.id)
		copyPending := v.pending && v.state == "cloning" && !review && !v.busy && !v.consumed
		if err != nil || job.RequestID != plan.approval() || !copyPending && (job.UUID != v.external || job.Digest != plan.approval() || job.Volume != filepath.Join(dir, "rr-"+v.external+".raw")) {
			return fail("Manual inspection required")
		}
		obs, err := c.Inspect(ctx, c.Spec().Target)
		if err != nil || obs.UUID != v.external || obs.Identity != (provider.Identity{InstanceID: v.id, Generation: 1, OwnerID: "lv-" + job.RequestID}) || obs.Resources != worker.item.Resources || obs.Template || !obs.CloneComplete || obs.TemplateRevision != worker.p.Digest || obs.ResourcePool != w.name {
			return fail("Identity mismatch")
		}
		if copyPending {
			if obs.Running {
				return fail("Manual inspection required")
			}
		} else if v.pending {
			op, e := w.a.clones.PendingPilot(ctx, job, worker.item.Lifecycle)
			if review || e != nil || op == nil || !(op.Action == "start" && obs.Running || op.Action == "stop" && !obs.Running) {
				return fail("Manual inspection required")
			}
		} else if (v.state == "running") != obs.Running || v.state != "prepared" && v.state != "running" && v.state != "stopped" {
			return fail("Manual inspection required")
		}
		row := recoveryEntry{Provider: worker.p.Name, Pool: w.name, Instance: v.id, UUID: obs.UUID, Node: w.item.Node, State: v.state, Consumed: v.consumed, Digest: job.Digest, Reason: "Verified"}
		if w.m.registry != nil {
			prior, e := w.m.registry.PreviousGuest(ctx, v.id, 1)
			row.Bound = e == nil
			if row.Bound && (prior.PlanID != job.RequestID || prior.UUID != job.UUID) || !row.Bound && (!errors.Is(e, sql.ErrNoRows) || v.busy || v.consumed) {
				return fail("Identity mismatch")
			}
		}
		if v.busy && (w.a.observer == nil || w.a.observer.RefreshPilot(ctx, w.item.Installation) != nil || w.registration(ctx, &row) != nil) {
			return fail("Check GitHub registration")
		}
		out = append(out, row)
	}
	if len(out) == 0 {
		return []recoveryEntry{{Pool: w.name, Reason: "Verified"}}, true
	}
	return out, true
}
