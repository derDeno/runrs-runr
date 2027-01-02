package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/libvirt"
	"github.com/derDeno/runrs-runr/internal/provider/simulation"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

// Publish the synchronous local clone's fixed resources and hardware UUID.
type kvmFixture struct {
	*simulation.Cluster
	machine libvirt.Config
}

func (f kvmFixture) Create(ctx context.Context, r provider.CreateRequest) (provider.Operation, error) {
	op, err := f.Cluster.Create(ctx, r)
	if err == nil {
		v, e := f.Cluster.Inspect(ctx, r.Spec.Target)
		if e != nil {
			return op, e
		}
		v.UUID = f.machine.UUID
		v.Resources = f.machine.Resources
		f.Put(v)
	}
	return op, err
}

func TestLibvirtPilotJournal(t *testing.T) {
	ctx := t.Context()
	data := t.TempDir()
	db, err := scheduler.OpenStore(ctx, filepath.Join(data, "pilot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	j := pool.Clones{DB: db, Now: time.Now}
	m := libvirt.Config{Pool: "pilot", Node: "n1", Directory: "/storage", UUID: "abcabcab-1234-4567-89ab-0123456789ab", SHA256: "revision", Resources: provider.Resources{CPUs: 2, MemoryMiB: 2048, DiskGiB: 1, Network: "isolated"}}
	p := kvmPlan{Machine: m, RunnerGroupID: 30, Native: scheduler.GuestConfig{Profile: "vm-libvirt-pilot", InstallationID: 10}}
	adapter := kvmFixture{simulation.New(simulation.Config{Node: m.Node, ResourcePool: m.Pool, Storage: m.Directory}, time.Now), m}
	run := func(action string, want error) {
		t.Helper()
		_, err := p.execute(ctx, adapter, j, data, action)
		if !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", action, err, want)
		}
	}
	run("clone", nil)
	run("clone", provider.ErrCapacity)
	p.RunnerGroupID++
	run("start", provider.ErrConflict)
	p.RunnerGroupID--
	adapter.FailNext(nil, provider.ErrUnknown)
	run("start", provider.ErrUnknown)
	run("delete", provider.ErrUnknown)
	run("start", nil)
	run("delete", provider.ErrConflict)
	run("stop", nil)
	if _, err := db.ExecContext(ctx, `INSERT INTO reservations(id,host,generation,installation,organization,profile,phase,changed_at) VALUES ('hold',?,1,10,'team','vm-libvirt-pilot','running',1)`, "vm:lv-"+m.UUID); err != nil {
		t.Fatal(err)
	}
	run("delete", provider.ErrConflict)
	if _, err := db.ExecContext(ctx, "UPDATE reservations SET phase='closed'"); err != nil {
		t.Fatal(err)
	}
	run("delete", nil)
	job, err := j.Pilot(ctx, "lv-"+m.UUID)
	if err != nil || job.State != "deleted" {
		t.Fatal(job.State, err)
	}
	if creates, deletes := adapter.Calls(); creates != 1 || deletes != 1 {
		t.Fatal(creates, deletes)
	}
}

func TestLibvirtNoAlternateRoute(t *testing.T) {
	p := kvmPlan{Machine: libvirt.Config{Pool: "pilot"}, RunnerGroupID: 30, Native: scheduler.GuestConfig{Profile: "vm-libvirt-pilot", InstallationID: 10}}
	settings := github.Settings{Profiles: map[string]string{p.Native.Profile: "rr-vm-libvirt-pilot"}, Apps: []github.App{{Installations: []github.Installation{{ID: 10, RunnerGroupID: 30}}}}}
	if err := p.route(settings); err != nil {
		t.Fatal(err)
	}
	settings.Apps[0].Installations[0].RunnerGroupID = 20
	if err := p.route(settings); err == nil {
		t.Fatal("accepted a different group")
	}
	settings.Apps[0].Installations[0].RunnerGroupID = 30
	settings.Profiles[p.Native.Profile] = "rr-vm-proxmox"
	if err := p.route(settings); err == nil {
		t.Fatal("accepted another pool's label")
	}
}
