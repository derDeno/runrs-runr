package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/libvirt"
	"github.com/derDeno/runrs-runr/internal/provider/simulation"
)

func (f kvmFixture) Spec() provider.Spec {
	c, _ := libvirt.New(f.machine)
	return c.Spec()
}
func (f kvmFixture) VerifyTemplate(context.Context) error { return nil }
func (f kvmFixture) GuestMAC(context.Context, provider.InstanceRequest) (string, error) {
	return "52:54:00:ab:cd:01", nil
}
func (f kvmFixture) Identity(context.Context, provider.InstanceRequest) (bootstrap.Identity, error) {
	return bootstrap.Identity{}, bootstrap.ErrIdentity
}

func TestWebLibvirtScaling(t *testing.T) {
	t.Run("local", func(t *testing.T) { webKVM(t, false, false) })
	t.Run("SSH", func(t *testing.T) { webKVM(t, true, false) })
}
func TestTemplateWorkflow(t *testing.T)    { webKVM(t, true, true) }
func TestDynamicKVMPlacement(t *testing.T) { webKVMMode(t, false, false, true, false) }

func webKVM(t *testing.T, remote, trial bool) { webKVMMode(t, remote, trial, false, false) }

func TestRollingKVM(t *testing.T) { webKVMMode(t, false, false, false, true) }
func webKVMMode(t *testing.T, remote, trial, dynamic, rolling bool) {
	ctx := t.Context()
	m := webPoolServer(t, true)
	registry, e := host.OpenRegistry(ctx, filepath.Join(m.data, "hosts.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer registry.Close()
	m.registry = registry
	root, err := os.MkdirTemp("/tmp", "rr")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"templates", "pools"} {
		if err = os.Mkdir(filepath.Join(root, dir), 0750); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(filepath.Join(root, "templates", "linux.raw"), make([]byte, 512), 0600); err != nil {
		t.Fatal(err)
	}
	m.kvmCatalog = func(_ context.Context, dir string) (provider.Catalog, error) {
		if dir != root {
			return provider.Catalog{}, provider.ErrInvalid
		}
		return provider.Catalog{Targets: []provider.Placement{{Node: "kvm01", Template: "linux", Bridge: "isolated"}}}, nil
	}
	var clusters sync.Map
	m.kvmOpen = func(cfg libvirt.Config) (localVM, error) {
		c, _ := clusters.LoadOrStore(cfg.UUID, simulation.New(simulation.Config{Node: cfg.Node, Storage: cfg.Directory, ResourcePool: cfg.Pool}, time.Now))
		return kvmFixture{c.(*simulation.Cluster), cfg}, nil
	}
	call := func(action, name string, version int, fields url.Values, want error) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/admin/configuration", nil)
		r.PostForm = url.Values{"action": {"infra-" + action}, "name": {name}, "version": {strconv.Itoa(version)}, "revision": {strconv.Itoa(m.revision)}, "infra_revision": {strconv.Itoa(m.config.InfraRevision)}}
		for k, v := range fields {
			r.PostForm[k] = v
		}
		res := httptest.NewRecorder()
		if err := m.change(res, r); err != want {
			t.Fatalf("%s: %v, want %v", action, err, want)
		}
		if action == "inventory" && want == nil {
			var inv provider.Catalog
			if json.Unmarshal(res.Body.Bytes(), &inv) != nil || len(inv.Targets) != 1 || inv.Targets[0].Template != "linux" || strings.Contains(res.Body.String(), root) {
				t.Fatal("invalid inventory", inv)
			}
		}
	}
	fields := url.Values{"template": {"linux"}, "node": {"kvm01"}, "bridge": {"isolated"}, "disk_limit": {"64"}, "agent_version": {"devel"}, "runner_version": {"2.339.1"}, "sha256": {strings.Repeat("a", 64)}}
	t.Setenv("RUNRS_LIBVIRT_ROOT", "")
	call("provider-libvirt", "kvm", 0, fields, errVMInvalid)
	if remote {
		setupKVMSSH(t, root, &managedServer{kvmOpen: m.kvmOpen, kvmCatalog: m.kvmCatalog})
		m.kvmOpen = nil
		fields.Set("remote", "missing")
		call("provider-libvirt", "kvm", 0, fields, errVMInvalid)
		fields.Set("remote", "lab")
	} else {
		t.Setenv("RUNRS_LIBVIRT_ROOT", root)
	}
	call("inventory", "", 0, url.Values{"kind": {"libvirt"}, "remote": {fields.Get("remote")}}, nil)
	fields.Set("template", "../secret")
	call("provider-libvirt", "kvm", 0, fields, errVMInvalid)
	fields.Set("template", "linux")
	call("provider-libvirt", "kvm", 0, fields, nil)
	p := m.config.Providers["kvm"]
	scope := p.Scope
	probe, err := p.localMachine("medium", localUUID(), provider.Resources{Network: p.Bridge, CPUs: 2, MemoryMiB: 1024, DiskGiB: 1, ReserveGiB: 1})
	if err != nil || p.checkSpace(ctx, probe, 1) != nil {
		t.Fatal("cannot check first batch before mkdir", err)
	}
	probe.Resources.DiskGiB = 65536
	if p.checkSpace(ctx, probe, 10000) != provider.ErrCapacity {
		t.Fatal("oversized batch accepted")
	}
	if remote && (!strings.HasPrefix(scope, remoteScopePrefix) || p.RemotePin == "") {
		t.Fatal("unbound remote")
	}
	call("provider-approve", "kvm", 1, nil, errVMProvider)
	call("provider-check", "kvm", 1, nil, nil)
	if trial {
		testTemplateWorkflow(t, m, call)
		return
	}
	call("provider-approve", "kvm", 1, nil, nil)
	call("budget", "kvm", 1, url.Values{"instances": {"2"}, "creating": {"2"}, "cpus": {"4"}, "memory": {"8192"}, "disk": {"64"}, "ips": {"2"}}, nil)
	form := url.Values{"provider": {"kvm"}, "installation": {"100"}, "group": {"10"}, "label": {"rr-vm-local"}, "cores": {"2"}, "memory": {"4096"}, "disk": {"32"}, "max_instances": {"3"}, "max_creating": {"2"}, "min_ready": {"1"}, "idle_seconds": {"60"}, "clone_seconds": {"900"}, "priority": {"60"}}
	call("preview", "medium", 0, form, errVMInvalid)
	form.Set("automatic", "yes")
	form.Set("lifetime_seconds", "600")
	form.Set("ready_seconds", "601")
	call("preview", "medium", 0, form, errVMInvalid)
	form.Set("ready_seconds", "60")
	form.Set("boot_seconds", "31")
	form.Set("registration_seconds", "100")
	form.Set("disposal_seconds", "47")
	if rolling {
		form.Set("max_instances", "2")
		form.Set("min_ready", "2")
		form.Set("disk", "2")
	}
	if dynamic {
		sample := provider.NodeLoad{CPUs: 8, CPUPercent: 25, TotalMiB: 32768, FreeMiB: 16384}
		setupKVMSSH(t, root, &managedServer{kvmOpen: m.kvmOpen, kvmCatalog: m.kvmCatalog, kvmLoad: func(context.Context) (provider.NodeLoad, error) { return sample, nil }})
		fields.Set("remote", "lab")
		call("provider-libvirt", "east", 0, fields, nil)
		call("provider-check", "east", 1, nil, nil)
		call("provider-approve", "east", 1, nil, nil)
		if got, err := m.config.Providers["east"].measure(context.Background(), m); err != nil || got != sample {
			t.Fatalf("SSH load: %+v %v", got, err)
		}
		scope = min(scope, m.config.Providers["east"].Scope)
		form.Set("disk", "2")
		form.Set("min_ready", "2")
		for _, id := range []string{"missing", "kvm", "east,east"} {
			form.Set("extra_providers", id)
			call("preview", "medium", 0, form, errPlacement)
		}
		form.Set("extra_providers", "east")
	}
	call("preview", "medium", 0, form, nil)
	call("activate", "medium", 1, nil, nil)
	if err = m.policy.Change(ctx, control.Audit{Actor: "admin", Action: "resume"}, func(s *control.Settings) error { s.StartsPaused = false; return nil }); err != nil {
		t.Fatal(err)
	}
	a := m.active.Load()
	groups := m.scaleGroups(a)
	if len(groups[scope]) != 1 {
		t.Fatal("missing local worker", groups)
	}
	worker := groups[scope][0]
	if err = worker.tick(ctx); err != nil {
		t.Fatal(err)
	}
	list := func() []scaleMember {
		items, err := members(ctx, a.clones, "medium")
		if err != nil {
			t.Fatal(err)
		}
		return items
	}
	if rolling {
		if len(list()) != 2 {
			t.Fatal(list())
		}
		if err = os.WriteFile(filepath.Join(root, "templates", "updated.raw"), make([]byte, 512), 0600); err != nil {
			t.Fatal(err)
		}
		fields.Set("template", "updated")
		fields.Set("sha256", strings.Repeat("b", 64))
		call("provider-libvirt", "next", 0, fields, nil)
		call("provider-check", "next", 1, nil, nil)
		form.Set("provider", "next")
		form.Set("label", "rr-vm-other")
		call("update-preview", "medium", 2, form, errRollout)
		form.Set("label", "rr-vm-local")
		form.Set("memory", "3072")
		call("update-preview", "medium", 2, form, nil)
		call("rollout", "medium", 2, nil, errRollout)
		call("follow", "medium", 2, nil, nil)
		call("provider-libvirt", "next", 1, fields, errVMBusy)
		call("update-preview", "medium", 2, form, errVMConflict)
		if m.config.Updates["medium"].Draft == nil || len(m.config.Pools["medium"]) != 2 {
			t.Fatal("preview changed active revision")
		}
		call("provider-approve", "next", 1, nil, nil)
		if m.active.Load() != a || m.config.Updates["medium"].Through != 2 {
			t.Fatal("did not update in place")
		}
		call("provider-libvirt", "kvm", 1, fields, errVMBusy)
		call("update-preview", "medium", 3, form, errVMConflict)
		for step := 0; step < 4; step++ {
			worker = m.scaleGroups(a)[scope][0]
			if err = worker.tick(ctx); err != nil {
				t.Fatal(step, err)
			}
			rows := list()
			if len(rows) != 1+step%2 {
				t.Fatal("rollout pace", step, rows)
			}
			if step == 1 {
				var raw []byte
				if err = m.db.QueryRow("SELECT body FROM managed_config").Scan(&raw); err != nil {
					t.Fatal(err)
				}
				m.config, err = loadManagedConfig(raw)
				if err != nil {
					t.Fatal(err)
				}
				worker = m.scaleGroups(a)[scope][0]
				if entries, ok := worker.inspect(ctx, true); !ok || len(entries) != 2 {
					t.Fatal("mixed restore", entries)
				}
				call("pause", "medium", 3, nil, nil)
				call("activate", "medium", 4, nil, nil)
			}
		}
		for _, v := range list() {
			if v.placement != "next" || v.revision <= 2 {
				t.Fatal("stale", v)
			}
		}
		if len(m.config.Updates) != 0 {
			t.Fatal("not complete")
		}
		form.Set("max_instances", "1")
		form.Set("min_ready", "1")
		form.Set("max_creating", "1")
		call("update-preview", "medium", 5, form, nil)
		call("discard-update", "medium", 5, nil, nil)
		call("update-preview", "medium", 5, form, nil)
		call("rollout", "medium", 5, nil, nil)
		worker = m.scaleGroups(a)[scope][0]
		for range 4 {
			if err = worker.tick(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if rows := list(); len(rows) != 1 || rows[0].revision != 6 {
			t.Fatal("scale down", rows)
		}
		// An assigned guest must remain on its original plan until the job finishes.
		busy := list()[0]
		if err = worker.step(ctx, busy, "start"); err != nil {
			t.Fatal(err)
		}
		if _, err = a.clones.DB.Exec(`INSERT INTO reservations(id,host,generation,installation,organization,profile,phase,changed_at,actual_repository,actual_job)
 VALUES('working',?,1,100,'lab','vm-medium','registered',1,123,456)`, "vm:"+busy.id); err != nil {
			t.Fatal(err)
		}
		if _, err = a.clones.DB.Exec("UPDATE vm_instances SET consumed_at=1 WHERE instance_id=?", busy.id); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		m.guests = map[string]*webGuest{busy.id: {id: busy.id, pool: "medium", done: done}}
		form.Set("memory", "2048")
		call("update-preview", "medium", 6, form, nil)
		call("rollout", "medium", 6, nil, nil)
		worker = m.scaleGroups(a)[scope][0]
		if err = worker.tick(ctx); err != nil {
			t.Fatal(err)
		}
		if rows := list(); len(rows) != 1 || rows[0].id != busy.id || rows[0].state != "running" || !rows[0].busy {
			t.Fatal("interrupted job", rows)
		}
		call("maintain", "next", 1, nil, nil)
		if err = worker.tick(ctx); err != nil {
			t.Fatal(err)
		}
		if rows := list(); len(rows) != 1 || rows[0].state != "running" || !rows[0].busy {
			t.Fatal("maintenance interrupted job", rows)
		}
		call("reopen", "next", 1, nil, nil)
		if m.infrastructure(ctx).Updates["medium"].Remaining != 1 {
			t.Fatal("lost progress")
		}
		close(done)
		if _, err = a.clones.DB.Exec("UPDATE reservations SET phase='closed' WHERE id='working'"); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			if err = worker.tick(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if rows := list(); len(rows) != 1 || rows[0].revision != 7 || rows[0].id == busy.id {
			t.Fatal("finished job not replaced", rows)
		}
		return
	}
	if dynamic {
		rows := list()
		if len(rows) != 2 || rows[0].placement == rows[1].placement || rows[0].state != "prepared" || rows[1].state != "prepared" {
			t.Fatal("unbalanced", rows)
		}
		worker = m.scaleGroups(a)[scope][0]
		if entries, ok := worker.inspect(ctx, true); !ok {
			t.Fatal("restore", entries)
		}
		call("provider-libvirt", "east", 1, fields, errVMBusy)
		pin := func(id string) {
			if _, err := a.clones.DB.ExecContext(ctx, "UPDATE vm_instances SET placement_id=? WHERE instance_id=?", id, rows[0].id); err != nil {
				t.Fatal(err)
			}
		}
		pin("")
		if _, ok := worker.inspect(ctx, true); ok {
			t.Fatal("ambiguous placement released")
		}
		pin(rows[0].placement)
		call("maintain", "kvm", 0, nil, errVMConflict)
		call("maintain", "kvm", 1, nil, nil)
		call("maintain", "kvm", 1, nil, errVMConflict)
		var raw []byte
		if err = m.db.QueryRow("SELECT body FROM managed_config").Scan(&raw); err != nil {
			t.Fatal(err)
		}
		restored, err := loadManagedConfig(raw)
		if err != nil || !restored.Maintenance[p.nodeKey()] {
			t.Fatal("maintenance lost", err)
		}
		if err = worker.tick(ctx); err != nil {
			t.Fatal(err)
		}
		rows = list()
		if len(rows) != 2 || rows[0].placement != "east" || rows[1].placement != "east" {
			t.Fatal("maintenance did not move reserve", rows)
		}
		for _, n := range m.nodes(ctx) {
			if n.Maintenance && n.Booked.Instances != 0 || !n.Maintenance && (n.Booked.Instances != 2 || n.PendingMiB != 8192) {
				t.Fatal("incorrect bookings", n)
			}
		}
		call("reopen", "kvm", 1, nil, nil)
		call("drain", "medium", 2, nil, nil)
		worker = m.scaleGroups(m.active.Load())[scope][0]
		if err = worker.tick(ctx); err != nil {
			t.Fatal(err)
		}
		if len(list()) != 0 {
			t.Fatal("drain", list())
		}
		call("activate", "medium", 3, nil, nil)
		m.kvmOpen = func(libvirt.Config) (localVM, error) { return nil, provider.ErrCapacity }
		worker = m.scaleGroups(m.active.Load())[scope][0]
		if err = worker.tick(ctx); err != nil {
			t.Fatal(err)
		}
		if rows = list(); len(rows) != 2 || rows[0].placement != "east" || rows[1].placement != "east" {
			t.Fatal("failed preflight did not redirect new clones", rows)
		}
		return
	}
	if rows := list(); len(rows) != 1 || rows[0].state != "prepared" {
		t.Fatal("warm clone", rows)
	}
	// The last step of a synchronous clone may have been lost. Recover
	// the existing UUID without copying or sending a second creation request.
	first := list()[0]
	if _, err = a.clones.DB.ExecContext(ctx, "UPDATE vm_operations SET result=NULL,finished_at=NULL WHERE instance_id=?", first.id); err != nil {
		t.Fatal(err)
	}
	if _, err = a.clones.DB.ExecContext(ctx, "UPDATE vm_instances SET state='cloning',guest_uuid=NULL,pilot_digest='',pilot_volume='' WHERE instance_id=?", first.id); err != nil {
		t.Fatal(err)
	}
	if _, ok := worker.inspect(ctx, true); ok {
		t.Fatal("restore released with unfinished clone")
	}
	if entries, ok := worker.inspect(ctx, false); !ok {
		t.Fatal("completed local copy not recognized", entries)
	}
	if err = worker.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := list(); len(got) != 1 || got[0].id != first.id || got[0].state != "prepared" {
		t.Fatal("did not recover copy", got)
	}
	// Simulate elapsed time on disk so a freshly constructed worker uses
	// the original deadline, even when minReady still calls for this slot.
	worker = m.scaleGroups(a)[scope][0]
	if worker.item.Lifecycle.Ready != 60 || list()[0].prepared <= 0 {
		t.Fatal("missing lifecycle", worker.item.Lifecycle)
	}
	if _, err = a.clones.DB.ExecContext(ctx, "UPDATE vm_operations SET started_at=started_at-61000,finished_at=finished_at-61000 WHERE instance_id=?", first.id); err != nil {
		t.Fatal(err)
	}
	stale, e := a.clones.Pilot(ctx, first.id)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.clones.BeginPilotAction(ctx, stale, "start", worker.item.Lifecycle); e != provider.ErrConflict {
		t.Fatal("admitted expired reserve", e)
	}
	if e = worker.tick(ctx); e != nil {
		t.Fatal(e)
	}
	if e = worker.tick(ctx); e != nil {
		t.Fatal(e)
	}
	if got := list(); len(got) != 1 || got[0].id == first.id || got[0].state != "prepared" {
		t.Fatal("reserve not renewed", got)
	}
	if got, e := a.clones.Pilot(ctx, first.id); e != nil || got.State != "deleted" {
		t.Fatal("old reserve not deleted", got.State, e)
	}
	// A fresh reserve can also age out at the lifetime boundary even
	// when its preparation just completed. Check the displayed clock too.
	fresh := list()[0]
	if _, err = a.clones.DB.ExecContext(ctx, "UPDATE vm_operations SET started_at=started_at-601000 WHERE instance_id=?", fresh.id); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, instance := range m.infrastructure(ctx).Instances {
		if instance.ID == fresh.id {
			found = instance.AdmissionLimit == "lifetime" && instance.AdmissionUntil == instance.Created+600000
		}
	}
	if !found {
		t.Fatal("incorrect lifetime deadline")
	}
	if err = worker.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if err = worker.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := list(); len(got) != 1 || got[0].id == fresh.id {
		t.Fatal("expired VM reused", got)
	}
	if err = worker.balance(ctx, 5); err != nil {
		t.Fatal(err)
	}
	rows := list()
	if len(rows) != 2 || rows[0].external == rows[1].external {
		t.Fatal("expected 2 unique UUIDs", rows)
	}
	if entries, ok := worker.inspect(ctx, true); !ok || len(entries) != 2 {
		t.Fatal("recovery", entries)
	}
	if used, err := a.clones.ClusterUsage(ctx, scope); err != nil || used.CPUs != 4 || used.Instances != 2 {
		t.Fatal("budget", used, err)
	}
	for _, row := range rows {
		if row.state != "running" {
			continue
		}
		job, e := a.clones.Pilot(ctx, row.id)
		if e != nil {
			t.Fatal(e)
		}
		_, e = registry.BindGuest(ctx, row.id, 1, job.RequestID, bootstrap.Identity{UUID: row.external, Key: make([]byte, 32)}, time.Now().Add(time.Minute))
		if e != nil {
			t.Fatal(e)
		}
		if e = worker.step(ctx, row, "run"); e != nil {
			t.Fatal(e)
		}
		latest, e := a.clones.Pilot(ctx, row.id)
		if e != nil || latest.State != "stopped" {
			t.Fatal("reused an old guest binding", latest.State, e)
		}
	}
	raw, _ := json.Marshal(m.infrastructure(ctx))
	if strings.Contains(string(raw), root) || remote && (strings.Contains(string(raw), p.RemotePin) || strings.Contains(string(raw), "127.0.0.1") || strings.Contains(string(raw), "ssh-ed25519")) {
		t.Fatal("storage root exposed")
	}
	call("pause", "medium", 2, nil, nil)
	if err = worker.guard(ctx); err == nil {
		t.Fatal("stale worker after pause")
	}
	if len(m.scaleGroups(a)) != 0 {
		t.Fatal("paused worker active")
	}
	call("drain", "medium", 3, nil, nil)
	worker = m.scaleGroups(a)[scope][0]
	for range 4 {
		if err = worker.tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if rows = list(); len(rows) != 0 {
		t.Fatal("drain", rows)
	}
	orphan := filepath.Join(root, "pools", "medium", "untracked.raw")
	if err = os.WriteFile(orphan, []byte("foreign"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := worker.inspect(ctx, true); ok {
		t.Fatal("ignored foreign disk")
	}
	call("activate", "medium", 4, nil, errLocalCheck)
	if _, err = os.Stat(orphan); err != nil {
		t.Fatal(err)
	}
	call("provider-lock", "kvm", 1, nil, nil)
	if len(m.scaleGroups(a)) != 0 {
		t.Fatal("locked provider active")
	}
}
