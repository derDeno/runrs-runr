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
	for _, scenario := range []string{"normal", "aging", "job timeout", "pickup timeout", "trusted", "unverified", "changed trust", "manifest", "privileges", "lost POST", "policy", "busy", "consumed", "canceled", "lost delivery", "expired", "mirror", "fallback", "required", "certificate", "forbidden", "interrupted", "invalid result"} {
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
			cacheResult := map[string]string{"mirror": host.GuestMirror, "fallback": host.GuestUnavailable, "required": host.GuestDisabled, "certificate": host.GuestTLS, "forbidden": host.GuestDenied, "interrupted": host.GuestInterrupted, "invalid result": "not a cache status"}[scenario]
			if cacheResult != "" {
				cfg.Cache = host.GuestCachePolicy{Mode: "preferred", Origin: "https://mirror.test"}
				if scenario == "required" {
					cfg.Cache.Mode = "required"
				}
			}
			if scenario == "trusted" || scenario == "unverified" || scenario == "changed trust" {
				cfg.Manifest.Trust = "docker-sudo"
				if scenario != "unverified" {
					if _, err := db.Exec("UPDATE vm_instances SET manifest_key=lower(hex(randomblob(32))),template_result='Passed'"); err != nil {
						t.Fatal(err)
					}
				}
			}
			if scenario == "job timeout" || scenario == "pickup timeout" {
				cfg.JobTimeout = 20 * time.Second
				cfg.PickupTimeout = 10 * time.Second
			}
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
			report.Sudo, report.Docker = cfg.Manifest.Trust.Sudo(), cfg.Manifest.Trust.Docker()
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
			if cacheResult != "" {
				now := pilot.s.now()
				pilot.s.now = func() time.Time { return now }
				for attempt := 1; attempt <= 3; attempt++ {
					if err != nil || reply.Cache == nil || *reply.Cache != cfg.Cache || reply.Assignment != nil || f.remote.creates != 0 {
						t.Fatal("cache preflight missing", reply, err)
					}
					if scenario == "interrupted" {
						if err := pilot.AbortCacheCheck(ctx); err != nil {
							t.Fatal(err)
						}
						var decision string
						if err := db.QueryRow("SELECT cache_decision FROM vm_instances").Scan(&decision); err != nil || decision != "blocked" {
							t.Fatal(decision, err)
						}
						return
					}
					report.CacheResult = cacheResult
					reply, err = pilot.Poll(ctx, report)
					report.CacheResult = ""
					if cfg.Cache.Allows(cacheResult) {
						break
					}
					var count int
					if e := db.QueryRow("SELECT count(*) FROM reservations").Scan(&count); e != nil || count != 0 || f.remote.creates != 0 || reply.Assignment != nil {
						t.Fatal("unsafe registration", e)
					}
					if scenario != "required" || attempt == 3 {
						if err == nil {
							t.Fatal("accepted failed source")
						}
						if scenario != "invalid result" {
							var consumed bool
							var reason string
							if e := db.QueryRow("SELECT consumed_at IS NOT NULL,cache_result FROM vm_instances").Scan(&consumed, &reason); e != nil || !consumed || reason != cacheResult {
								t.Fatal("missing blocked decision", e, reason)
							}
						}
						return
					}
					if err != nil || reply.Cache != nil {
						t.Fatal("no backoff", err)
					}
					now = now.Add(6 * time.Second)
					reply, err = pilot.Poll(ctx, report)
				}
			}
			if scenario == "unverified" || scenario == "manifest" || scenario == "privileges" || scenario == "expired" {
				if err == nil || f.remote.creates != 0 {
					t.Fatal("unsafe admission")
				}
				return
			}
			if err != nil || reply.Assignment == nil || reply.Assignment.Action != host.Prepare {
				t.Fatal("missing prepare", err)
			}
			report.ID, report.Phase = reply.Assignment.ID, host.Prepared
			if scenario == "changed trust" {
				report.Docker = false
				reply, err = pilot.Poll(ctx, report)
				if err == nil || reply.Assignment != nil || f.remote.creates != 0 {
					t.Fatal("issued JIT after trust drift")
				}
				return
			}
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
				pilot.EndDiagnostics(ctx)
				var interrupted bool
				if err = db.QueryRow("SELECT interrupted FROM vm_diagnostics WHERE assignment_id=? AND exit_code IS NULL", report.ID).Scan(&interrupted); err != nil || !interrupted {
					t.Fatal("missing disconnect", err)
				}
				f.restart()
				recovered, err := NewGuestPilot(f.scheduler.db, nil, f.remote, cfg, b, nil)
				if err != nil || recovered.ReconcileStopped(ctx) != nil || f.remote.deleted != 1 || f.remote.creates != 1 {
					t.Fatal("recovery failed", err)
				}
				return
			}
			report.Phase = host.Running
			if scenario == "normal" {
				bad := report
				bad.Diagnostics = 0xffff
				if _, err = pilot.Poll(ctx, bad); err == nil {
					t.Fatal("invalid diagnostic flags")
				}
				bad = report
				bad.ID = "wrong"
				bad.Diagnostics = host.DiagChecked | host.DiagFound | host.DiagAccess
				if _, err = pilot.Poll(ctx, bad); err == nil {
					t.Fatal("wrong reservation")
				}
				report.Diagnostics = host.DiagChecked | host.DiagFound | host.DiagDisk
			}
			if scenario == "aging" {
				pilot.s.now = func() time.Time { return b.ExpiresAt.Add(time.Second) }
				f.remote.actual[report.ID] = github.ActualJob{ID: 91, Repository: 100}
			}
			if scenario == "job timeout" || scenario == "pickup timeout" {
				now := time.Now().Truncate(time.Millisecond)
				pilot.s.now = func() time.Time { return now }
				if scenario == "job timeout" {
					f.remote.actual[report.ID] = github.ActualJob{ID: 91, Repository: 100}
				}
				if r, e := pilot.Poll(ctx, report); e != nil || r.Assignment != nil {
					t.Fatal("premature stop", r, e)
				}
				now = now.Add(11 * time.Second)
				if r, e := pilot.Poll(ctx, report); e != nil || r.Assignment != nil {
					t.Fatal("pickup", r, e)
				}
				if scenario == "pickup timeout" {
					if f.remote.drained != 1 {
						t.Fatal("routing still active")
					}
					now = now.Add(settleTime)
				} else {
					if f.remote.drained != 0 {
						t.Fatal("busy runner drained")
					}
					now = now.Add(9 * time.Second)
				}
				r, e := pilot.Poll(ctx, report)
				if e != nil || r.Assignment == nil || r.Assignment.Action != host.Stop || f.remote.deleted != 0 {
					t.Fatal("missing controlled stop", r, e)
				}
				report.Phase, report.ExitCode = host.Exited, 143
				if r, e := pilot.Poll(ctx, report); e != nil || !r.Finished || f.remote.deleted != 1 {
					t.Fatal("cleanup failed", r, e)
				}
				return
			}
			if running, e := pilot.Poll(ctx, report); e != nil || running.Assignment != nil {
				t.Fatal("interrupted running job", running, e)
			}
			report.Phase, report.ExitCode = host.Exited, 1
			if scenario == "normal" {
				report.Diagnostics = host.DiagChecked | host.DiagFound | host.DiagTLS
			}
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
			if scenario == "normal" {
				pilot.EndDiagnostics(ctx)
				var flags host.GuestDiagnostics
				var code int
				var interrupted bool
				if err = db.QueryRow("SELECT flags,exit_code,interrupted FROM vm_diagnostics WHERE assignment_id=? AND running_at IS NOT NULL AND ended_at IS NOT NULL", report.ID).Scan(&flags, &code, &interrupted); err != nil || flags != report.Diagnostics|host.DiagDisk || code != 1 || interrupted {
					t.Fatal(flags, code, interrupted, err)
				}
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
