package main

import (
	"net"
	"net/url"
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
	go func() {
		done <- p.checkFor(worker.item).run(ctx, host.NewGuestStream(server), a.clones.DB, job, plan.Native.Manifest)
	}()
	stream := host.NewGuestStream(client)
	r := templateSample()
	r.Manifest = plan.Native.Manifest
	r.Sudo, r.Docker, r.Probe.Timezone = true, true, "UTC"
	for i, report := range []host.GuestReport{{Manifest: r.Manifest, Sudo: true, Docker: true}, r} {
		if err = stream.Send(report); err != nil {
			t.Fatal(err)
		}
		var reply host.GuestReply
		if err = stream.Receive(&reply, time.Second); err != nil || reply.Assignment != nil || i == 0 && reply.Timezone != "UTC" || reply.Probe != (i == 0) || reply.ProbeDone != (i == 1) {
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
	if trial == nil || trial.State != "deleted" || trial.Result != "Passed" || !trial.Metrics.Sudo || !trial.Metrics.Docker || trial.Metrics.CPUs != 2 || trial.Metrics.FreeMiB != 4096 || len(trial.Metrics.Tools) != 1 {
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
