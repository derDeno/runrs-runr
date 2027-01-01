package scheduler

import (
	"context"
	"errors"
	"github.com/derDeno/runrs-runr/internal/github"
	"sync"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/host"
)

func TestNativeGuestReservation(t *testing.T) {
	for _, scenario := range []string{"normal", "manifest", "privileges", "lost POST", "policy", "busy", "consumed", "canceled", "lost delivery", "expired"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			f := newFixture(t, demand(200, 1), demand(100, 2))
			db := f.scheduler.db
			_, err := db.Exec(`INSERT INTO vm_instances(instance_id,provider_id,cluster_scope,external_id,node,resource_pool,pool_id,pool_revision,template_revision,generation,owner_id,state,desired_state,deadline,guest_uuid)
 VALUES('vm1','p','c','301','n','pool','pool',1,'rev',1,'owner','running','running',1,'abc');
 INSERT INTO vm_operations(request_id,instance_id,generation,action,parameter_hash,started_at,next_check,attempts,result)
 VALUES('plan','vm1',1,'pilot-clone',X'00',1,1,1,'cloned')`)
			if err != nil {
				t.Fatal(err)
			}
			cfg := GuestConfig{InstallationID: 100, Profile: "general", Budget: Profile{Parallel: 1, CPUs: 1, MemoryBytes: 10, MinFreeBytes: 50}, Manifest: host.GuestManifest{OS: "linux", Arch: "amd64", AgentVersion: "devel", RunnerVersion: "2.339.1", RunnerDir: "/opt/runrs-runr/runner"}}
			b := host.GuestBinding{InstanceID: "vm1", Generation: 1, UUID: "abc", PlanID: "plan", ExpiresAt: time.Now().Add(time.Minute)}
			checks := 0
			pilot, err := NewGuestPilot(db, nil, f.remote, cfg, b, func(context.Context) error {
				checks++
				if scenario == "policy" && checks == 2 {
					return errors.New("identity revoked")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			report := host.GuestReport{Manifest: cfg.Manifest, CPUs: 2, FreeRAM: 100, TotalRAM: 150, FreeDisk: 100}
			if scenario == "manifest" {
				report.Manifest.RunnerVersion = "other"
			}
			if scenario == "privileges" {
				report.Docker = true
			}
			if scenario == "expired" {
				pilot.s.now = func() time.Time { return b.ExpiresAt }
			}
			reply, err := pilot.Poll(ctx, report)
			if scenario == "manifest" || scenario == "privileges" || scenario == "expired" {
				if err == nil || f.remote.creates != 0 {
					t.Fatal("unsafe admission")
				}
				return
			}
			if err != nil || reply.Assignment == nil || reply.Assignment.Action != host.Prepare {
				t.Fatal("missing prepare", err)
			}
			report.ID, report.Phase = reply.Assignment.ID, host.Prepared
			f.remote.loseResponse = scenario == "lost POST"
			if scenario == "consumed" {
				if _, err = db.Exec("UPDATE vm_instances SET consumed_at=1"); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "canceled" {
				f.remote.dropOnCreate = 2
			}
			reply, err = pilot.Poll(ctx, report)
			if scenario == "canceled" {
				if err != nil || reply.Assignment != nil {
					t.Fatal("delivered after demand disappeared")
				}
				reply, err = pilot.Poll(ctx, report)
				if err != nil || reply.Assignment == nil || reply.Assignment.Action != host.Cancel {
					t.Fatal("cancel missing", err)
				}
				report.Phase, report.ExitCode = host.Exited, 143
				reply, err = pilot.Poll(ctx, report)
				if err != nil || !reply.Finished {
					t.Fatal("cancel cleanup", err)
				}
				return
			}
			if scenario == "policy" || scenario == "consumed" || scenario == "lost POST" {
				if err == nil || reply.Assignment != nil {
					t.Fatal("unexpected delivery")
				}
				if scenario == "lost POST" {
					if pilot.ReconcileStopped(ctx) == nil {
						t.Fatal("skip reconciliation")
					}
					if err := pilot.ReconcileStopped(ctx); err != nil || f.remote.deleted != 1 {
						t.Fatal("registration not removed", err)
					}
				}
				return
			}
			if err != nil || reply.Assignment == nil || reply.Assignment.Action != host.Start || reply.Assignment.JIT == "" || checks != 2 || f.remote.creates != 1 {
				t.Fatal("missing launch", err)
			}
			var used bool
			if err := db.QueryRow("SELECT consumed_at IS NOT NULL FROM vm_instances").Scan(&used); err != nil || !used {
				t.Fatal("not consumed before delivery", err)
			}
			if _, err := pilot.Poll(ctx, report); err == nil {
				t.Fatal("prepared replay accepted")
			}
			if scenario == "lost delivery" {
				f.restart()
				recovered, err := NewGuestPilot(f.scheduler.db, nil, f.remote, cfg, b, nil)
				if err != nil || recovered.ReconcileStopped(ctx) != nil || f.remote.deleted != 1 || f.remote.creates != 1 {
					t.Fatal("recovery failed", err)
				}
				return
			}
			report.Phase = host.Running
			if _, err = pilot.Poll(ctx, report); err != nil {
				t.Fatal(err)
			}
			report.Phase, report.ExitCode = host.Exited, 1
			if scenario == "busy" {
				f.remote.busy = true
				if r, err := pilot.Poll(ctx, report); err != nil || r.Finished || f.remote.deleted != 0 {
					t.Fatal("busy runner removed", err)
				}
				f.remote.busy = false
			}
			reply, err = pilot.Poll(ctx, report)
			if err != nil || !reply.Finished || f.remote.deleted != 1 {
				t.Fatal("cleanup failed", err)
			}
			if _, err := pilot.Poll(ctx, report); err == nil {
				t.Fatal("guest reused")
			}
		})
	}
}

func TestParallelGuestReservations(t *testing.T) {
	for _, jobs := range []int{1, 2} {
		queue := []github.Demand{demand(100, 1), demand(100, 2)}
		f := newFixture(t, queue[:jobs]...)
		cfg := GuestConfig{InstallationID: 100, Profile: "general", PoolLimit: 2, Budget: Profile{Parallel: 1, CPUs: 1, MemoryBytes: 10, MinFreeBytes: 50}, Manifest: host.GuestManifest{OS: "linux", Arch: "amd64", AgentVersion: "devel", RunnerVersion: "2.339.1", RunnerDir: "/opt/runrs-runr/runner"}}
		report := host.GuestReport{Manifest: cfg.Manifest, CPUs: 2, FreeRAM: 100, TotalRAM: 150, FreeDisk: 100}
		db := f.scheduler.db
		pilots := make([]*GuestPilot, 2)
		for i, id := range []string{"a", "b"} {
			_, err := db.Exec(`INSERT INTO vm_instances(instance_id,provider_id,cluster_scope,external_id,node,resource_pool,pool_id,pool_revision,template_revision,generation,owner_id,state,desired_state,deadline,guest_uuid)
 VALUES(?,'p','c',?,'n','pool','pool',1,'rev',1,'owner','running','running',1,?)`, id, id, id)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec(`INSERT INTO vm_operations(request_id,instance_id,generation,action,parameter_hash,started_at,next_check,attempts,result) VALUES(?,?,1,'pilot-clone',X'00',1,1,1,'verified')`, id, id)
			if err != nil {
				t.Fatal(err)
			}
			b := host.GuestBinding{InstanceID: id, Generation: 1, UUID: id, PlanID: id, ExpiresAt: time.Now().Add(time.Minute)}
			pilots[i], err = NewGuestPilot(db, nil, f.remote, cfg, b, func(context.Context) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		replies := make([]host.GuestReply, 2)
		for i, p := range pilots {
			wg.Go(func() {
				reply, err := p.Poll(t.Context(), report)
				if err != nil {
					t.Error(err)
				}
				replies[i] = reply
			})
		}
		wg.Wait()
		for i, reply := range replies {
			if reply.Assignment == nil {
				continue
			}
			r := report
			r.ID = reply.Assignment.ID
			r.Phase = host.Prepared
			start, err := pilots[i].Poll(t.Context(), r)
			if err != nil || start.Assignment == nil || start.Assignment.Action != host.Start || start.Assignment.ID != r.ID {
				t.Fatalf("guest %d: %v %v", i, start.Assignment, err)
			}
		}
		if f.remote.creates != jobs {
			t.Fatalf("%d jobs, %d registrations", jobs, f.remote.creates)
		}
	}
}
