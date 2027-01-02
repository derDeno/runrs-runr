package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
	"github.com/derDeno/runrs-runr/internal/webui"
)

type recoveryEntry struct {
	Provider                                       string
	Pool, Instance, Node, State, Reason            string
	Assignment, Phase, RunnerStatus                string
	UUID, Digest, InventoryHash                    string
	VMID                                           int
	Runner, Job                                    int64
	Busy, Finished, Bound, Consumed, AccessPending bool
}
type restoreReview struct {
	Token   string
	Entries []recoveryEntry
	Ready   bool
	digest  string
	expires time.Time
}

func (m *managedServer) beginRecovery() {
	m.retries = nil
	m.recovery = map[string][]recoveryEntry{}
	for name, h := range m.config.Pools {
		if h[len(h)-1].ManagedVM() {
			m.recovery[name] = nil
		}
	}
}

func (w realPool) registration(ctx context.Context, e *recoveryEntry) error {
	var installation int64
	var profile string
	err := w.a.clones.DB.QueryRowContext(ctx, `SELECT id,installation,profile,phase,runner_id,actual_job FROM reservations WHERE host=? AND generation=1 AND phase!='closed'`, "vm:"+e.Instance).Scan(&e.Assignment, &installation, &profile, &e.Phase, &e.Runner, &e.Job)
	if err != nil || installation != w.item.Installation || profile != "vm-"+w.name || w.a.observer == nil {
		return errVMConflict
	}
	gh, err := w.a.observer.Pilot([]int64{installation}, []string{profile})
	if err != nil {
		return err
	}
	remote, err := gh.Find(ctx, installation, e.Assignment)
	if err != nil || remote.ID != 0 && e.Runner != 0 && remote.ID != e.Runner {
		return errVMConflict
	}
	if e.Runner == 0 {
		e.Runner = remote.ID
	} else if remote.ID == 0 {
		remote, err = gh.Runner(ctx, installation, e.Runner, e.Assignment)
		if err != nil {
			return err
		}
	}
	e.Busy, e.RunnerStatus = remote.Busy, remote.Status
	if e.Runner != 0 {
		job, err := gh.Assigned(ctx, installation, e.Runner)
		if err != nil || e.Job != 0 && e.Job != job.ID {
			return errVMConflict
		}
		e.Job, e.Finished = job.ID, job.Finished
	}
	return nil
}

// Proxmox access is read-only here. A completed UPID may advance the
// local journal, but an interrupted write is never submitted again.
func (w realPool) inspect(ctx context.Context, review bool) ([]recoveryEntry, bool) {
	if w.a == nil || w.a.clones == nil {
		return []recoveryEntry{{Pool: w.name, Reason: "Inventory unavailable"}}, false
	}
	group, err := members(ctx, w.a.clones, w.name)
	if err != nil {
		return []recoveryEntry{{Pool: w.name, Reason: "Inventory unavailable"}}, false
	}
	// A paused, empty trial hands the range to the production pool.
	// Only the owning pool should report that inventory on restore.
	if len(group) == 0 && w.item.Kind == "proxmox" && w.item.TemplateTest && !w.item.Enabled && !w.item.Draining {
		w.m.mu.RLock()
		claimed := false
		for name, h := range w.m.config.Pools {
			current := h[len(h)-1]
			if name != w.name && !current.TemplateTest && current.Uses(w.p.Name) && current.Overlaps(w.item) {
				claimed = true
				break
			}
		}
		w.m.mu.RUnlock()
		if claimed {
			return []recoveryEntry{{Pool: w.name, Provider: w.p.Name, Reason: "Verified"}}, true
		}
	}
	targets, err := w.targets(group)
	if err != nil {
		return []recoveryEntry{{Pool: w.name, Reason: "Identity mismatch"}}, false
	}
	var all []recoveryEntry
	ok := true
	for _, target := range targets {
		subset := targetMembers(group, target.p.Name)
		// Each disjoint range needs its own inventory and template check.
		if target.item.Kind == "proxmox" {
			var prev *realPool
			var retiring, current []scaleMember
			for _, v := range subset {
				if v.previous != nil && v.previous.item.VMID != target.item.VMID {
					prev = v.previous
					retiring = append(retiring, v)
				} else {
					current = append(current, v)
				}
			}
			if prev != nil {
				rows, valid := prev.inspectTarget(ctx, review, retiring)
				for i := range rows {
					rows[i].Provider = prev.p.Name
				}
				all = append(all, rows...)
				ok = ok && valid
				subset = current
			}
		}
		rows, valid := target.inspectTarget(ctx, review, subset)
		for i := range rows {
			if rows[i].Provider == "" {
				rows[i].Provider = target.p.Name
			}
		}
		all = append(all, rows...)
		ok = ok && valid
	}
	return all, ok
}
func (w realPool) inspectTarget(ctx context.Context, review bool, group []scaleMember) ([]recoveryEntry, bool) {
	if w.item.Kind == "libvirt" {
		return w.inspectLocalGroup(ctx, review, group)
	}
	fail := func() ([]recoveryEntry, bool) {
		return []recoveryEntry{{Pool: w.name, Reason: "Inventory unavailable"}}, false
	}
	if w.a == nil || w.a.clones == nil || w.p.Scope != w.item.Connection.ClusterScope {
		return fail()
	}
	j := w.a.clones
	c, err := w.p.client(w.m.data)
	if err != nil {
		return fail()
	}
	defer c.Close()
	live, err := c.RangeInventory(ctx, w.item.VMID, w.item.LastVMID(), w.p.TemplateID, w.p.Node, w.p.Version)
	if err != nil {
		return fail()
	}
	var out []recoveryEntry
	refreshed := false
	ok := true
	for _, v := range group {
		vm, found := live[v.vmid]
		delete(live, v.vmid)
		e := recoveryEntry{Pool: w.name, Instance: v.id, VMID: v.vmid, Node: vm.Node, State: v.state, Consumed: v.consumed}
		check := func() string {
			worker := &w
			if v.previous != nil {
				worker = v.previous
			}
			cfg := worker.p.plan(worker.item)
			job, err := j.Pilot(ctx, v.id)
			var plan proxmox.Preview
			if err != nil || job.Generation != 1 || json.Unmarshal(job.Plan, &plan) != nil || job.RequestID != plan.Approval() || !c.Matches(plan) || plan.Target.VMID != v.vmid {
				return "Identity mismatch"
			}
			if w.item.Automatic {
				cfg, _, err = boundInstance(ctx, j, worker.p, w.name, worker.item, v.id)
			} else if w.item.Approval != job.RequestID {
				return "Identity mismatch"
			}
			if err != nil || cfg.Target != plan.Target || cfg.Pilot != plan.Pilot {
				return "Identity mismatch"
			}
			if v.pending {
				_, _ = followPilot(ctx, *j, c, cfg, w.m.data, "status", job.RequestID)
				return "Recheck task status"
			}
			if v.state == "quarantined" || v.state == "unknown" {
				return "Manual inspection required"
			}
			if !found || vm.Type != "qemu" || bool(vm.Template) || vm.Node != plan.Target.Node {
				return "VM missing or changed"
			}
			action := "stop"
			if v.state == "running" {
				action = "start"
			}
			e.UUID, e.Digest = job.UUID, job.Digest
			machine, err := c.VerifyAction(ctx, plan, proxmox.Machine{UUID: job.UUID, Volume: job.Volume, Digest: job.Digest}, action)
			if err != nil || machine.Status != vm.Status {
				return "VM missing or changed"
			}
			if w.m.registry == nil {
				return "Identity mismatch"
			}
			prior, err := w.m.registry.PreviousGuest(ctx, v.id, 1)
			e.Bound = err == nil
			if e.Bound {
				if prior.PlanID != job.RequestID || !strings.EqualFold(prior.UUID, job.UUID) {
					return "Identity mismatch"
				}
			} else if !errors.Is(err, sql.ErrNoRows) || v.consumed || v.busy {
				return "Identity mismatch"
			}
			e.AccessPending, err = pendingAccess(ctx, j.DB, v.id)
			if err != nil {
				return "Manual inspection required"
			}
			if v.busy {
				if !refreshed {
					if w.a.observer == nil || w.a.observer.RefreshPilot(ctx, w.item.Installation) != nil {
						return "Check GitHub registration"
					}
					refreshed = true
				}
				if w.registration(ctx, &e) != nil {
					return "Check GitHub registration"
				}
			} else if !review && e.Bound && !v.consumed && v.state == "running" {
				// Never reuse a generation whose one-time transport was lost.
				if _, err := j.DB.ExecContext(ctx, "UPDATE vm_instances SET consumed_at=? WHERE instance_id=? AND generation=1 AND consumed_at IS NULL", time.Now().UnixMilli(), v.id); err != nil {
					return "Identity mismatch"
				}
			}
			return ""
		}
		e.Reason = check()
		if e.Reason != "" {
			ok = false
		} else if e.AccessPending {
			e.Reason = "Remove guest file access"
		} else if v.busy {
			e.Reason = "Open registration"
		} else {
			e.Reason = "Verified"
		}
		if v.previous != nil {
			e.Provider = v.previous.p.Name
		}
		out = append(out, e)
	}
	for _, v := range live {
		reason := "Untracked VM"
		if strings.HasPrefix(v.Name, fmt.Sprintf("rr-%d-", v.VMID)) {
			reason = "Possible runner outside the journal"
		}
		raw, _ := json.Marshal(v)
		out = append(out, recoveryEntry{Pool: w.name, VMID: v.VMID, Node: v.Node, State: v.Status, Reason: reason, InventoryHash: fmt.Sprintf("%x", sha256.Sum256(raw))})
	}
	if len(out) == 0 {
		out = append(out, recoveryEntry{Pool: w.name, Reason: "Verified"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].VMID < out[j].VMID })
	return out, ok
}

func (m *managedServer) reviewRestore(w http.ResponseWriter, r *http.Request, action string) error {
	for k, vals := range r.PostForm {
		switch k {
		case "csrf", "action", "revision", "infra_revision", "ticket":
		default:
			return errVMInvalid
		}
		if len(vals) != 1 {
			return errVMInvalid
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	policy, err := m.policy.Read(ctx)
	if err != nil || !policy.StartsPaused || !policy.ProviderRestoreLock || m.revision != revision(r) || m.config.InfraRevision != numberField(r, "infra_revision") || len(m.scaling) > 0 {
		return errVMConflict
	}
	old := m.review
	release := action == "infra-release"
	if release && (old == nil || !old.Ready || old.Token == "" || value(r, "ticket") != old.Token || time.Now().After(old.expires)) {
		return errVMConflict
	}
	m.review = nil
	report := &restoreReview{Ready: true}
	a := m.active.Load()
	var names []string
	for name, h := range m.config.Pools {
		if h[len(h)-1].ManagedVM() {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	cfg := m.config
	err = m.externalVMCall(func() error {
		for _, name := range names {
			item, _ := cfg.Pools.Current(name)
			worker := realPool{a: a, m: m, name: name, item: item, p: cfg.Providers[item.Connection.ID]}
			entries, ok := worker.inspect(ctx, true)
			report.Entries = append(report.Entries, entries...)
			report.Ready = report.Ready && ok
		}
		if a != nil && a.clones != nil {
			if err := report.checkJournal(ctx, a.clones.DB); err != nil {
				return err
			}
		}
		return ctx.Err()
	})
	if err != nil || m.revision != revision(r) {
		return errVMConflict
	}
	raw, err := json.Marshal([]any{m.revision, m.config.InfraRevision, policy.Revision, report.Entries})
	if err != nil {
		return err
	}
	report.digest = fmt.Sprintf("%x", sha256.Sum256(raw))
	if release {
		if !report.Ready || old.digest != report.digest || time.Now().After(old.expires) {
			return errVMConflict
		}
		if err := m.policy.ReleaseRestore(ctx, policy.Revision, report.digest); err != nil {
			return err
		}
		m.beginRecovery()
	} else {
		if report.Ready {
			report.Token = rand.Text()
			report.expires = time.Now().Add(5 * time.Minute)
		}
		m.review = report
	}
	webui.Navigate(w, "/admin/configuration?section=infrastructure&tab=recovery&notice=saved")
	return nil
}

func (m *managedServer) scopeRecovering(scope string) bool {
	for name := range m.recovery {
		item, _ := m.config.Pools.Current(name)
		for _, t := range item.Targets() {
			if t.Connection.ClusterScope == scope {
				return true
			}
		}
	}
	return false
}

// A stopped transport cannot prove job completion. Keep occupied guests
// intact until the one-shot runner has finished or never received a launch.
func (w realPool) interruptedStopAllowed(ctx context.Context, v scaleMember) (bool, error) {
	e := recoveryEntry{Instance: v.id}
	if err := w.registration(ctx, &e); err != nil {
		return false, err
	}
	if e.Busy || e.RunnerStatus == "online" {
		return false, nil
	}
	return e.Job != 0 && e.Finished || !v.consumed && e.Job == 0, nil
}

func (w realPool) finishInterrupted(ctx context.Context, v scaleMember) error {
	safe, err := w.interruptedStopAllowed(ctx, v)
	if err != nil || !safe {
		return err
	}
	return w.step(ctx, v, "stop")
}

// Cross-check the report in the other direction too. In particular a
// restored reservation may refer to a VM absent from the restored catalog.
func (r *restoreReview) checkJournal(ctx context.Context, db *sql.DB) error {
	seen := map[string]bool{}
	for _, e := range r.Entries {
		if e.Instance != "" {
			seen[e.Instance] = true
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT i.instance_id,i.pool_id,CAST(i.external_id AS INTEGER),'' FROM vm_instances i
 JOIN vm_operations o USING(instance_id,generation) WHERE i.state!='deleted' AND o.action='pilot-clone'
 UNION ALL SELECT substr(r.host,4),r.profile,0,r.id FROM reservations r
 WHERE r.host LIKE 'vm:%' AND r.phase!='closed' AND NOT EXISTS(
 SELECT 1 FROM vm_instances i WHERE 'vm:'||i.instance_id=r.host AND i.generation=r.generation AND i.state!='deleted')
 ORDER BY 1,4`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e recoveryEntry
		if err := rows.Scan(&e.Instance, &e.Pool, &e.VMID, &e.Assignment); err != nil {
			return err
		}
		if e.Assignment != "" || !seen[e.Instance] {
			e.Reason = "Manual inspection required"
			r.Entries = append(r.Entries, e)
			r.Ready = false
		}
	}
	return rows.Err()
}
