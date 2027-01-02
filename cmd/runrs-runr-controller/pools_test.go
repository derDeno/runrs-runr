package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/admin"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/simulation"
	"github.com/derDeno/runrs-runr/internal/scheduler"
	"github.com/derDeno/runrs-runr/internal/sqlite"
	"github.com/derDeno/runrs-runr/internal/state"
)

func testPool() pool.Config {
	return pool.Config{Version: 1, Kind: "simulation", Connection: provider.Connection{ID: "lab", ClusterScope: "a"},
		Node: "n1", Storage: "local", ResourcePool: "pilot", TemplateRevision: "linux-v1", Label: "rr-vm-linux",
		Resources:    provider.Resources{CPUs: 2, MemoryMiB: 4096, DiskGiB: 30, Network: "vmbr1"},
		MaxInstances: 2, MaxCreating: 1, CloneSeconds: 60}
}

func poolServer(t *testing.T) *managedServer {
	t.Helper()
	ctx := t.Context()
	data := t.TempDir()
	db, err := sqlite.Open(ctx, filepath.Join(data, "setup.db"), setupSchema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	policy, err := control.Open(ctx, filepath.Join(data, "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { policy.Close() })
	m := &managedServer{ctx: ctx, data: data, db: db, policy: policy, access: admin.NewAccess(), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	t.Cleanup(func() {
		if active := m.active.Load(); active != nil {
			active.close()
		}
	})
	m.config = defaultConfig()
	m.config.CACert, m.config.CAKey, err = host.CreateAuthority()
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestManagedPoolPersistence(t *testing.T) {
	m := poolServer(t)
	if err := m.apply(t.Context(), m.config, "setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.data, "pilot.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected pilot store: %v", err)
	}
	save := func(cfg pool.Config, rev int) error {
		body, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		req := httptest.NewRequest("POST", "/api/admin/configuration", nil)
		req.PostForm = url.Values{"action": {"vm-pool"}, "name": {"linux"}, "revision": {strconv.Itoa(m.revision)}, "pool_revision": {strconv.Itoa(rev)}, "pool": {string(body)}}
		return m.change(httptest.NewRecorder(), req)
	}
	first := testPool()
	if err := save(first, 0); err != nil {
		t.Fatal(err)
	}
	active := m.active.Load()
	second := first
	second.TemplateRevision = "linux-v2"
	if err := save(second, 0); err == nil {
		t.Fatal("accepted stale revision")
	}
	bad := second
	bad.MaxCreating = 3
	if err := save(bad, 1); err == nil || m.active.Load() != active {
		t.Fatal("invalid update replaced runtime")
	}
	if err := save(second, 1); err != nil {
		t.Fatal(err)
	}
	if active.clones.Providers[first.Connection] != m.active.Load().clones.Providers[first.Connection] {
		t.Fatal("lost simulator on config reload")
	}
	if err := save(second, 2); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := m.db.QueryRow("SELECT body FROM managed_config WHERE id=1").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	saved, err := loadManagedConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	versions := saved.Pools["linux"]
	if len(versions) != 2 || !versions[0].Equal(first) || !versions[1].Equal(second) {
		t.Fatalf("unexpected versions: %+v", versions)
	}
	req := httptest.NewRequest("GET", "/api/admin/configuration?action=vm-pools", nil)
	if len(m.view(req).Pools["linux"]) != 2 {
		t.Fatal("missing pool revisions")
	}
}

func TestManagedPoolRecoveryWithoutHosts(t *testing.T) {
	m := poolServer(t)
	first := testPool()
	first.Enabled, first.Installation, first.RunnerGroupID = true, 100, 10
	retired := testPool()
	retired.TemplateRevision = "linux-v2"
	m.config.Pools = pool.Catalog{"linux": {first, retired}}
	if err := m.apply(t.Context(), m.config, "setup"); err != nil {
		t.Fatal(err)
	}
	active := m.active.Load()
	active.stop()
	job := pool.Clone{Connection: first.Connection, PoolID: "linux", PoolRevision: 1,
		Request: provider.CreateRequest{RequestID: "req", Identity: provider.Identity{InstanceID: "id", OwnerID: "controller", Generation: 1},
			Spec: provider.Spec{Target: provider.InstanceRef{ExternalID: "101", Node: first.Node}, TemplateRevision: first.TemplateRevision, Storage: first.Storage, ResourcePool: first.ResourcePool}}}
	if err := active.clones.Begin(t.Context(), job); !errors.Is(err, provider.ErrInvalid) {
		t.Fatal("stale revision accepted")
	}
	// Recreate an outstanding clone issued under the earlier enabled revision.
	old := *active.clones
	old.Catalog = pool.Catalog{"linux": {first}}
	if err := old.Begin(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	vm, err := old.Providers[first.Connection].Inspect(t.Context(), job.Request.Spec.Target)
	if err != nil {
		t.Fatal(err)
	}
	active.close()
	m.active.Store(nil)
	if err := m.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.policy.Close(); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "backup.tar.gz")
	keyPath := filepath.Join(t.TempDir(), "backup.key")
	if err := state.Keygen(m.data, keyPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RUNRS_BACKUP_KEY_FILE", keyPath)
	if err := state.Backup(t.Context(), m.data, archive); err != nil {
		t.Fatal(err)
	}
	m.data = t.TempDir()
	if err := state.Restore(t.Context(), m.data, archive); err != nil {
		t.Fatal(err)
	}
	m.db, err = sqlite.Open(t.Context(), filepath.Join(m.data, "setup.db"), setupSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer m.db.Close()
	var raw []byte
	if err = m.db.QueryRow("SELECT body FROM managed_config").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	saved, err := loadManagedConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := m.open(saved)
	if err != nil {
		t.Fatal(err)
	}
	m.active.Store(restarted)
	// External inventory is independent of the controller's SQLite journal.
	cluster := restarted.clones.Providers[first.Connection].(*simulation.Cluster)
	cluster.Put(vm)
	restarted.start()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var state string
		if err := restarted.clones.DB.QueryRow("SELECT state FROM vm_instances WHERE instance_id='id'").Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state == "configuring" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("reconciliation stuck at %s", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if creates, deletes := cluster.Calls(); creates != 0 || deletes != 0 {
		t.Fatal("recovery modified inventory")
	}
}

func TestManagedPoolValidation(t *testing.T) {
	cfg := defaultConfig()
	spec := testPool()
	spec.Enabled, spec.Installation, spec.RunnerGroupID = true, 100, 10
	cfg.Pools = pool.Catalog{"linux": {spec}}
	if cfg.validatePools() == nil {
		t.Fatal("accepted unconnected installation")
	}
	cfg.Apps = []managedApp{{ManagedApp: github.ManagedApp{Installations: []github.Installation{{ID: 100, RunnerGroupID: 10}}}}}
	if err := cfg.validatePools(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*pool.Config){
		func(v *pool.Config) { v.Kind = "proxmox" },
		func(v *pool.Config) { v.Version = 2 },
		func(v *pool.Config) { v.Connection.ClusterScope = "other" },
		func(v *pool.Config) { v.Label = "RR-LINUX" },
		func(v *pool.Config) { v.RunnerGroupID++ },
		func(v *pool.Config) { v.MinReady = 3 },
		func(v *pool.Config) { v.Resources.MemoryMiB = 0 },
	} {
		bad := spec
		change(&bad)
		cfg.Pools["linux"] = []pool.Config{spec, bad}
		if cfg.validatePools() == nil {
			t.Fatalf("accepted invalid change %+v", bad)
		}
	}
	cfg.Pools["linux"] = []pool.Config{spec}
	spec.Label = "RR-VM-LINUX"
	cfg.Pools["other"] = []pool.Config{spec}
	if cfg.validatePools() == nil {
		t.Fatal("duplicate route")
	}
}

type simulationQueue []github.Demand

func (q simulationQueue) Queue(context.Context) ([]github.Demand, error) { return q, nil }

func TestManagedPoolScalePolicy(t *testing.T) {
	m := poolServer(t)
	cfg := testPool()
	cfg.Enabled = true
	cfg.Installation = 100
	cfg.RunnerGroupID = 10
	cfg.IdleSeconds = 30
	cfg.MaxCreating = 2
	cfg.Budget = pool.Budget{Instances: 2, Creating: 2, CPUs: 4, MemoryMiB: 8192, DiskGiB: 60, IPs: 2}
	m.config.Pools = pool.Catalog{"linux": {cfg}}
	if err := m.config.Pools.Validate(); err != nil {
		t.Fatal(err)
	}
	c := m.poolRuntime(m.config)
	var err error
	c.DB, err = scheduler.OpenStore(t.Context(), filepath.Join(m.data, "pilot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.DB.Close()
	queue := simulationQueue{{Installation: 100, Profile: "vm-linux"}, {Installation: 99, Profile: "vm-linux"}, {Installation: 100, Profile: "linux"}}
	for _, policy := range []control.Settings{{StartsPaused: true}, {ProviderRestoreLock: true}, {PilotEnabled: map[int64]bool{100: false}}, {Installations: map[int64]string{100: control.Paused}}, {}} {
		if err := m.policy.Change(t.Context(), control.Audit{Actor: "test", Action: "policy"}, func(s *control.Settings) error { *s = policy; return nil }); err != nil {
			t.Fatal(err)
		}
		if err := scalePools(t.Context(), c, queue, m.policy, m.log); err != nil {
			t.Fatal(err)
		}
		creates, _ := c.Providers[cfg.Connection].(*simulation.Cluster).Calls()
		want := 0
		if !policy.StartsPaused && !policy.ProviderRestoreLock && policy.PilotEnabled == nil && policy.Installations == nil {
			want = 1
		}
		if creates != want {
			t.Fatalf("policy %+v: %d starts, want %d", policy, creates, want)
		}
	}
}
