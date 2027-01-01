package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/simulation"
)

func cloneFixture(f *testFixture) (pool.Clones, pool.Clone, *simulation.Cluster) {
	now := func() time.Time { return f.now }
	cluster := simulation.New(simulation.Config{Node: "n1", Storage: "local", ResourcePool: "pilot"}, now)
	job := pool.Clone{
		Connection: provider.Connection{ID: "first", ClusterScope: "a"},
		PoolID:     "linux", PoolRevision: 1, Deadline: f.now.Add(time.Minute),
		Request: provider.CreateRequest{
			RequestID: "req1", Identity: provider.Identity{InstanceID: "vm1", OwnerID: "controller", Generation: 1},
			Spec: provider.Spec{Target: provider.InstanceRef{ExternalID: "101", Node: "n1"}, Storage: "local", ResourcePool: "pilot", TemplateRevision: "linux-v1"},
		},
	}
	catalog := pool.Catalog{"linux": {{
		Version: 1, Kind: "simulation", Connection: job.Connection, Node: "n1", Storage: "local", ResourcePool: "pilot",
		TemplateRevision: "linux-v1", Enabled: true, CloneSeconds: 60, MaxCreating: 1, MaxInstances: 1,
		Resources: provider.Resources{CPUs: 1, MemoryMiB: 1024, DiskGiB: 8, Network: "test"},
		Label:     "rr-vm", Installation: 1, RunnerGroupID: 2,
	}}}
	return pool.Clones{DB: f.scheduler.db, Providers: provider.Registry{job.Connection: cluster}, Catalog: catalog, Now: now}, job, cluster
}

// Cancel after the external write so that even recording the error fails.
type interrupted struct {
	provider.Provider
	cancel context.CancelFunc
}

func (p interrupted) Create(ctx context.Context, r provider.CreateRequest) (provider.Operation, error) {
	op, err := p.Provider.Create(ctx, r)
	p.cancel()
	return op, err
}

func TestCloneCrashRecovery(t *testing.T) {
	for _, scenario := range []string{"unique", "duplicate", "shared UUID", "foreign", "template", "incomplete", "before"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t)
			c, job, cluster := cloneFixture(f)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c.Providers[job.Connection] = interrupted{cluster, cancel}
			if scenario == "before" {
				cluster.FailNext(provider.ErrUnknown, nil)
			} else {
				cluster.FailNext(nil, provider.ErrUnknown)
			}
			if err := c.Begin(ctx, job); !errors.Is(err, provider.ErrUnknown) || !errors.Is(err, context.Canceled) {
				t.Fatalf("expected interrupted write, got %v", err)
			}
			check := func(state, uuid, result string) {
				t.Helper()
				var gotState, gotUUID, gotResult string
				err := f.scheduler.db.QueryRow(`SELECT state,coalesce(guest_uuid,''),coalesce(result,'') FROM vm_instances JOIN vm_operations USING(instance_id) WHERE request_id='req1'`).Scan(&gotState, &gotUUID, &gotResult)
				if err != nil || gotState != state || gotUUID != uuid || gotResult != result {
					t.Fatalf("got %q %q %q, want %q %q %q: %v", gotState, gotUUID, gotResult, state, uuid, result, err)
				}
			}
			check("cloning", "", "")
			f.restart()
			c.DB = f.scheduler.db
			c.Providers = provider.Registry{job.Connection: cluster}
			vm, err := cluster.Inspect(t.Context(), job.Request.Spec.Target)
			if scenario != "before" && err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "duplicate":
				vm.Ref.ExternalID = "102"
				vm.UUID = "different"
				cluster.Put(vm)
			case "shared UUID":
				vm.Ref.ExternalID = "102"
				vm.Identity = provider.Identity{}
				cluster.Put(vm)
			case "foreign":
				vm.Identity.Generation++
				cluster.Put(vm)
			case "template":
				vm.Template = true
				cluster.Put(vm)
			case "incomplete":
				cluster.SetIncomplete(true)
			case "before":
				if err := c.Begin(t.Context(), job); err == nil {
					t.Fatal("replayed pending intent")
				}
			}
			err = c.Reconcile(t.Context())
			switch scenario {
			case "unique":
				if err != nil {
					t.Fatal(err)
				}
				check("configuring", "sim-req1", "verified")
			case "incomplete", "before":
				if !errors.Is(err, provider.ErrUnknown) {
					t.Fatal(err)
				}
				check("unknown", "", "")
				cluster.SetIncomplete(false)
				f.now = f.now.Add(time.Minute)
			default:
				if !errors.Is(err, provider.ErrConflict) {
					t.Fatal(err)
				}
				check("quarantined", "", "quarantined")
			}
			f.restart()
			c.DB = f.scheduler.db
			err = c.Reconcile(t.Context())
			if scenario == "before" {
				if !errors.Is(err, provider.ErrUnknown) {
					t.Fatal(err)
				}
				check("quarantined", "", "quarantined")
			} else if err != nil {
				t.Fatal(err)
			}
			if scenario == "incomplete" || scenario == "unique" {
				check("configuring", "sim-req1", "verified")
			}
			if creates, deletes := cluster.Calls(); creates != 1 || deletes != 0 {
				t.Fatalf("creates=%d deletes=%d", creates, deletes)
			}
		})
	}
}

func TestCloneTargetClaimScopedByCluster(t *testing.T) {
	f := newFixture(t)
	c, job, first := cloneFixture(f)
	_, _, second := cloneFixture(f)
	if err := c.Begin(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	job.Connection.ID = "second"
	job.PoolID = "second"
	cfg, _ := c.Catalog.Current("linux")
	cfg.Connection = job.Connection
	cfg.Label = "rr-second"
	c.Catalog[job.PoolID] = []pool.Config{cfg}
	job.Request.RequestID = "req2"
	job.Request.Identity.InstanceID = "vm2"
	c.Providers[job.Connection] = second
	if err := c.Begin(t.Context(), job); err == nil {
		t.Fatal("same target claimed twice through different connections")
	}
	job.Connection = provider.Connection{ID: "third", ClusterScope: "b"}
	cfg.Connection = job.Connection
	c.Catalog[job.PoolID] = append(c.Catalog[job.PoolID], cfg)
	job.PoolRevision++
	c.Providers[job.Connection] = second
	if err := c.Begin(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	f.restart()
	c.DB = f.scheduler.db
	if err := c.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := c.DB.QueryRow("SELECT count(DISTINCT guest_uuid) FROM vm_instances WHERE state='configuring' AND external_id='101'").Scan(&count); err != nil || count != 2 {
		t.Fatalf("verified guests=%d: %v", count, err)
	}
	for _, cluster := range []*simulation.Cluster{first, second} {
		if creates, deletes := cluster.Calls(); creates != 1 || deletes != 0 {
			t.Fatalf("creates=%d deletes=%d", creates, deletes)
		}
	}
}
