package main

import (
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/scheduler"
	"net"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/host"
)

func templateSample() host.GuestReport {
	return host.GuestReport{CPUs: 2, TotalRAM: 4 << 30, FreeRAM: 2 << 30, FreeDisk: 4 << 30, Probe: &host.TemplateProbe{Writable: true, Git: true, Unix: time.Now().Unix(), AgentSHA256: strings.Repeat("a", 64), RunnerSHA256: strings.Repeat("b", 64)}}
}
func TestTemplateRequirements(t *testing.T) {
	c := templateCheck{Spec: templateManifest{CPUs: 2, MemoryMiB: 4096, DiskGiB: 16, FreeMiB: 1024, Git: true, AgentSHA256: strings.Repeat("a", 64)}}
	for name, change := range map[string]func(*host.GuestReport){
		"clock":       func(r *host.GuestReport) { r.Probe.Unix -= 121 },
		"permissions": func(r *host.GuestReport) { r.Docker = true },
		"version":     func(r *host.GuestReport) { r.Manifest.AgentVersion = "unexpected" },
		"hash":        func(r *host.GuestReport) { r.Probe.AgentSHA256 = strings.Repeat("b", 64) },
		"git":         func(r *host.GuestReport) { r.Probe.Git = false },
		"write":       func(r *host.GuestReport) { r.Probe.Writable = false },
		"disk":        func(r *host.GuestReport) { r.FreeDisk = 512 << 20 },
		"cpu":         func(r *host.GuestReport) { r.CPUs = 1 },
		"memory":      func(r *host.GuestReport) { r.FreeRAM = 0 },
		"missing":     func(r *host.GuestReport) { r.Probe = nil },
	} {
		r := templateSample()
		change(&r)
		if c.evaluate(r, host.GuestManifest{}, time.Now()) == "Passed" {
			t.Error(name)
		}
	}
}

func testTemplateWorkflow(t *testing.T, m *managedServer, call func(string, string, int, url.Values, error)) {
	t.Helper()
	ctx := t.Context()
	spec := url.Values{"min_cpu": {"2"}, "min_ram": {"2048"}, "min_disk": {"20"}, "free_disk": {"1024"}, "git": {"yes"}, "agent_sha256": {"invalid"}}
	call("provider-manifest", "kvm", 1, spec, errManifest)
	spec.Set("agent_sha256", strings.Repeat("A", 64))
	spec.Set("sudo", "yes")
	call("provider-manifest", "kvm", 1, spec, errVMInvalid)
	spec.Del("sudo")
	spec.Set("trust", "root")
	call("provider-manifest", "kvm", 1, spec, errGuestTrust)
	spec.Set("trust", "docker-sudo")
	spec.Set("free_ram", "2048")
	call("provider-manifest", "kvm", 1, spec, errManifest)
	spec.Set("free_ram", "768")
	spec.Set("timezone", "../UTC")
	call("provider-manifest", "kvm", 1, spec, errManifest)
	spec.Set("timezone", "UTC")
	spec.Set("dhcp", "yes")
	call("provider-manifest", "kvm", 1, spec, errManifest)
	spec.Set("network_check", "yes")
	spec.Set("guest_cidr", "10.42.0.1/16")
	call("provider-manifest", "kvm", 1, spec, errManifest)
	spec.Set("guest_cidr", "10.42.0.0/16")
	spec.Set("root_fs", "yes")
	spec.Set("github_tls", "yes")
	call("provider-manifest", "kvm", 1, spec, nil)
	call("provider-check", "kvm", 1, nil, errVMConflict)
	call("provider-check", "kvm", 2, nil, nil)
	call("provider-approve", "kvm", 2, nil, errTrial)
	form := url.Values{"provider": {"kvm"}, "installation": {"100"}, "group": {"10"}, "label": {"rr-vm-test"}, "cores": {"1"}, "memory": {"4096"}, "disk": {"32"}, "max_instances": {"1"}, "max_creating": {"1"}, "min_ready": {"0"}, "idle_seconds": {"30"}, "clone_seconds": {"900"}, "automatic": {"yes"}}
	call("preview", "medium", 0, form, errGuestTrust)
	form.Set("guest_rights", "docker-sudo")
	call("preview", "medium", 0, form, errGuestTrust)
	form.Set("label", "rr-vm-docker-sudo-test")
	call("preview", "medium", 0, form, errManifest)
	form.Set("cores", "2")
	call("preview", "medium", 0, form, errVMProvider)
	form.Set("template_test", "yes")
	form.Set("min_ready", "1")
	call("preview", "medium", 0, form, errVMInvalid)
	form.Set("min_ready", "0")
	call("preview", "medium", 0, form, nil)
	call("activate", "medium", 1, nil, nil)
	call("provider-manifest", "kvm", 2, spec, errVMBusy)
	pause := func(b bool) {
		if err := m.policy.Change(ctx, control.Audit{Actor: "admin", Action: "resume"}, func(s *control.Settings) error { s.StartsPaused = b; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	pause(false)
	a := m.active.Load()
	p := m.config.Providers["kvm"]
	worker := m.scaleGroups(a)[p.Scope][0]
	tick := func() {
		t.Helper()
		if err := worker.tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	tick()
	trial := m.latestTrial(ctx, p)
	if trial == nil || trial.State != "running" {
		t.Fatal("trial", trial)
	}
	job, err := a.clones.Pilot(ctx, trial.Instance)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := worker.localPlan(job.UUID)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Native.Manifest.Trust != "docker-sudo" || plan.Native.Budget.MemoryBytes != 768<<20 {
		t.Fatal("guest policy missing")
	}
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	done := make(chan error, 1)
	check := p.checkFor(worker.item)
	check.ExpectedMAC = "52:54:00:ab:cd:01"
	go func() {
		done <- check.run(ctx, host.NewGuestStream(server), a.clones.DB, job, plan.Native.Manifest)
	}()
	stream := host.NewGuestStream(client)
	r := templateSample()
	r.Manifest = plan.Native.Manifest
	r.Probe.Validation = validatedGuest()
	r.Sudo, r.Docker, r.Probe.Timezone = true, true, "UTC"
	for i, report := range []host.GuestReport{{Manifest: r.Manifest, Sudo: true, Docker: true}, r} {
		if err = stream.Send(report); err != nil {
			t.Fatal(err)
		}
		var reply host.GuestReply
		if err = stream.Receive(&reply, time.Second); err != nil || reply.Assignment != nil || i == 0 && (reply.Timezone != "UTC" || reply.Checks != p.Manifest.Checks) || reply.Probe != (i == 0) || reply.ProbeDone != (i == 1) {
			t.Fatal("probe", reply, err)
		}
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	call("provider-approve", "kvm", 2, nil, errTrial)
	finished := make(chan struct{})
	close(finished)
	m.guests = map[string]*webGuest{trial.Instance: {done: finished}}
	tick()
	tick()
	worker = m.scaleGroups(a)[p.Scope][0]
	tick()
	trial = m.latestTrial(ctx, p)
	if trial == nil || trial.State != "deleted" || trial.Result != "Passed" || !trial.Metrics.Network || trial.Metrics.DiskMiB != 32768 || !trial.Metrics.Sudo || !trial.Metrics.Docker || trial.Metrics.CPUs != 2 || trial.Metrics.FreeMiB != 4096 || len(trial.Metrics.Tools) != 1 {
		t.Fatal("cleanup", trial)
	}
	var count int
	if err = a.clones.DB.QueryRowContext(ctx, "SELECT count(*) FROM reservations").Scan(&count); err != nil || count != 0 {
		t.Fatal("reservation", count, err)
	}
	pause(true)
	call("pause", "medium", 2, nil, nil)
	call("provider-approve", "kvm", 2, nil, nil)
	form.Del("template_test")
	call("preview", "medium", 3, form, nil)
	current, _ := m.config.Pools.Current("medium")
	if current.TemplateTest || current.ManifestKey != p.manifestKey() {
		t.Fatal("manifest not bound")
	}
	changed, err := m.copyConfig(m.revision)
	if err != nil {
		t.Fatal(err)
	}
	changed.Apps[0].Installations[0].Repositories[0].ID++
	if changed.trustedRoute(current) || changed.routeAllowed("medium", current) != errGuestTrust {
		t.Fatal("accepted changed repository group")
	}
	call("provider-manifest", "kvm", 2, spec, nil)
	call("provider-check", "kvm", 3, nil, nil)
	call("provider-approve", "kvm", 3, nil, errTrial)
	call("activate", "medium", 4, nil, errVMProvider)
}

func validatedGuest() host.GuestValidation {
	return host.GuestValidation{DiskBytes: 32 << 30, OffsetBytes: 1 << 20, PartitionBytes: 32766 << 20, FilesystemBytes: 32766 << 20, MAC: "52:54:00:ab:cd:01", IP: "10.42.0.22", DHCP: true, DNS: true, TLS: true}
}

func TestGuestValidation(t *testing.T) {
	v := validatedGuest()
	c := templateCheck{DiskGiB: 32, ExpectedMAC: v.MAC, Key: strings.Repeat("b", 64), Spec: templateManifest{GuestCIDR: "10.42.0.0/16", Checks: host.GuestChecks{RootFS: true, Network: true, DHCP: true, GitHub: true}}}
	if result := c.validateSystem(v); result != "Passed" {
		t.Fatal(result)
	}
	for name, change := range map[string]func(*host.GuestValidation){
		"disk":       func(v *host.GuestValidation) { v.DiskBytes-- },
		"partition":  func(v *host.GuestValidation) { v.PartitionBytes = 16 << 30; v.FilesystemBytes = v.PartitionBytes },
		"overflow":   func(v *host.GuestValidation) { v.OffsetBytes = ^uint64(0) },
		"filesystem": func(v *host.GuestValidation) { v.FilesystemBytes = 16 << 30 },
		"address":    func(v *host.GuestValidation) { v.IP = "10.43.1.1" },
		"loopback":   func(v *host.GuestValidation) { v.IP = "127.0.0.1" },
		"mac":        func(v *host.GuestValidation) { v.MAC = "52:54:00:ab:cd:02" },
		"dhcp":       func(v *host.GuestValidation) { v.DHCP = false },
		"dns":        func(v *host.GuestValidation) { v.DNS = false },
		"tls":        func(v *host.GuestValidation) { v.TLS = false },
	} {
		bad := v
		change(&bad)
		if c.validateSystem(bad) == "Passed" {
			t.Error(name)
		}
	}
	ctx := t.Context()
	db, err := scheduler.OpenStore(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := templateSample()
	r.Probe.Validation = v
	for _, id := range []string{"301", "302", "303"} {
		if id == "303" {
			if _, err = db.Exec("UPDATE vm_instances SET state='deleted' WHERE instance_id='301'"); err != nil {
				t.Fatal(err)
			}
		}
		_, err = db.Exec(`INSERT INTO vm_instances(instance_id,provider_id,cluster_scope,external_id,node,resource_pool,pool_id,pool_revision,template_revision,generation,owner_id,state,desired_state,deadline,guest_uuid)
 VALUES(?,'p','c',?,'n','pool','pool',1,'rev',1,'owner','running','running',1,?)`, id, id, id)
		if err != nil {
			t.Fatal(err)
		}
		err = c.record(ctx, db, pool.PilotClone{InstanceID: id, Generation: 1}, r, "Passed")
		if id == "302" && err != errManifest || id != "302" && err != nil {
			t.Fatal(id, err)
		}
		var metrics, result, hash string
		if err = db.QueryRow("SELECT template_metrics,template_result,guest_mac_hash FROM vm_instances WHERE instance_id=?", id).Scan(&metrics, &result, &hash); err != nil || strings.Contains(metrics, v.IP) || strings.Contains(metrics, v.MAC) || id == "302" && (result != "Guest MAC already in use" || hash != "") || id != "302" && len(hash) != 64 {
			t.Fatal(id, result, metrics, err)
		}
	}
}
