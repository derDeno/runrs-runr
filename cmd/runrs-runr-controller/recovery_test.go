package main

import (
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

func TestSharedBudgetAcrossConnections(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "pilot.db")
	open := func() pool.Clones {
		db, err := scheduler.OpenStore(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		return pool.Clones{DB: db, Now: time.Now, Budgets: map[string]pool.Budget{"shared": {Instances: 3, Creating: 2, CPUs: 3, MemoryMiB: 8192, DiskGiB: 64, IPs: 2}}}
	}
	j := open()
	claim := func(i int, scope string) error {
		id := strconv.Itoa(i)
		job := pool.Clone{Connection: provider.Connection{ID: "provider" + id, ClusterScope: scope}, PoolID: "pool" + id, PoolRevision: 1, Deadline: time.Now().Add(time.Minute),
			Request: provider.CreateRequest{RequestID: "request" + id, Identity: provider.Identity{InstanceID: "vm" + id, OwnerID: "owner", Generation: 1}, Spec: provider.Spec{Target: provider.InstanceRef{ExternalID: id, Node: "n1"}, Storage: "local", ResourcePool: "lab", TemplateRevision: "rev"}}}
		return j.ClaimPilot(ctx, job, []byte(`{"Target":{"Cores":2,"MemoryMiB":1024,"DiskGiB":16}}`))
	}
	results := make(chan error, 2)
	for i := 301; i <= 302; i++ {
		go func() { results <- claim(i, "shared") }()
	}
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, provider.ErrCapacity) {
		t.Fatal(a, b)
	}
	if _, err := j.DB.Exec("UPDATE vm_instances SET state='quarantined'"); err != nil {
		t.Fatal(err)
	}
	j.DB.Close()
	j = open()
	defer j.DB.Close()
	if err := claim(303, "shared"); !errors.Is(err, provider.ErrCapacity) {
		t.Fatal(err)
	}
	if err := claim(304, "elsewhere"); err != nil {
		t.Fatal(err)
	}
	used, err := j.ClusterUsage(ctx, "shared")
	if err != nil || used != (pool.Budget{Instances: 1, Creating: 1, CPUs: 2, MemoryMiB: 1024, DiskGiB: 16, IPs: 1}) {
		t.Fatal(used, err)
	}
	if _, err := j.DB.Exec("UPDATE vm_instances SET state='deleted' WHERE cluster_scope='shared'"); err != nil {
		t.Fatal(err)
	}
	if err := claim(305, "shared"); err != nil {
		t.Fatal(err)
	}
}

func TestClusterAdmissionOrder(t *testing.T) {
	m := poolServer(t)
	m.config.Pools = pool.Catalog{}
	m.config.Providers = map[string]vmProvider{}
	for name, priority := range map[string]int{"c": 100, "a": 0, "b": 100, "other": 2} {
		scope := "shared"
		if name == "other" {
			scope = name
		}
		p := vmProvider{vmDetails: vmDetails{Name: name, Scope: scope, Approved: true, Checked: true}}
		m.config.Providers[name] = p
		m.config.Pools[name] = []pool.Config{{Kind: "proxmox", Priority: priority, Automatic: true, Enabled: true, Connection: provider.Connection{ID: name, ClusterScope: scope}}}
	}
	g := m.scaleGroups(nil)
	if len(g) != 2 || len(g["shared"]) != 3 || g["shared"][0].name != "b" || g["shared"][1].name != "c" {
		t.Fatal("unstable order", g)
	}
	for range 10 {
		m.recordRetry("b", true)
	}
	if g = m.scaleGroups(nil); len(g["shared"]) != 2 || m.retries["b"].delay != time.Minute {
		t.Fatal("failed pool should back off", g)
	}
	m.recordRetry("b", false)
	m.recovery = map[string][]recoveryEntry{"a": nil}
	if g = m.scaleGroups(nil); len(g["shared"]) != 1 || g["shared"][0].name != "a" || len(g["other"]) != 1 {
		t.Fatal(g)
	}
	m.scaling = map[string]bool{"a": true}
	if g = m.scaleGroups(nil); len(g) != 1 || len(g["other"]) != 1 {
		t.Fatal(g)
	}
}

func TestSharedStartLimit(t *testing.T) {
	ctx := t.Context()
	db, err := scheduler.OpenStore(ctx, filepath.Join(t.TempDir(), "pilot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	j := pool.Clones{DB: db, Now: time.Now, Budgets: map[string]pool.Budget{"a": {Instances: 2, Creating: 1, CPUs: 4, MemoryMiB: 4096, DiskGiB: 32, IPs: 2}}}
	var guests []pool.PilotClone
	for _, id := range []string{"301", "302"} {
		job := pool.Clone{Connection: provider.Connection{ID: id, ClusterScope: "a"}, PoolID: id, PoolRevision: 1, Deadline: time.Now().Add(time.Minute),
			Request: provider.CreateRequest{RequestID: id, Identity: provider.Identity{InstanceID: id, OwnerID: "owner", Generation: 1}, Spec: provider.Spec{Target: provider.InstanceRef{ExternalID: id, Node: "n1"}, Storage: "local", ResourcePool: "lab", TemplateRevision: "rev"}}}
		if err := j.ClaimPilot(ctx, job, []byte(`{"Template":{"Cores":2,"MemoryMiB":2048},"Target":{"DiskGiB":16}}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("UPDATE vm_operations SET result='verified' WHERE instance_id=?", id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("UPDATE vm_instances SET state='prepared',guest_uuid=?,pilot_volume='disk',pilot_digest='digest' WHERE instance_id=?", id, id); err != nil {
			t.Fatal(err)
		}
		guest, err := j.Pilot(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		guests = append(guests, guest)
	}
	if _, err := j.BeginPilotAction(ctx, guests[0], "start", provider.Lifecycle{}); err != nil {
		t.Fatal(err)
	}
	if _, err := j.BeginPilotAction(ctx, guests[1], "start", provider.Lifecycle{}); !errors.Is(err, provider.ErrCapacity) {
		t.Fatal(err)
	}
	used, err := j.ClusterUsage(ctx, "a")
	if err != nil || used != j.Budgets["a"] {
		t.Fatal(used, err)
	}
	report := restoreReview{Ready: true}
	if err := report.checkJournal(ctx, db); err != nil || report.Ready || len(report.Entries) != 2 {
		t.Fatal(report, err)
	}
}

func TestUnavailableProviderLeavesSelfManagedReservationsAlone(t *testing.T) {
	ctx := t.Context()
	m := poolServer(t)
	db, err := scheduler.OpenStore(ctx, filepath.Join(m.data, "pilot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, `INSERT INTO reservations(id,host,generation,installation,organization,profile,phase,changed_at)
 VALUES ('job1','mac',1,100,'test','macos','running',1),('job2','linux',1,100,'test','general','running',1)`)
	if err != nil {
		t.Fatal(err)
	}
	item := testPool()
	item.Kind = "proxmox"
	m.config.Pools = pool.Catalog{"linux": {item}}
	m.beginRecovery()
	w := realPool{m: m, a: &managedRuntime{clones: &pool.Clones{DB: db}}, item: item, name: "linux", p: vmProvider{SecretRef: "missing"}}
	w.p.Scope = item.Connection.ClusterScope
	if entries, ok := w.inspect(ctx, true); ok || len(entries) != 1 || entries[0].Reason != "Inventory unavailable" {
		t.Fatal(entries)
	}
	group, err := members(ctx, w.a.clones, w.name)
	if err != nil || len(group) != 0 {
		t.Fatal("self-managed host became a VM candidate", group, err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM reservations WHERE phase='running'").Scan(&count); err != nil || count != 2 {
		t.Fatal("lost self-managed reservations", err)
	}
	policy, err := m.policy.Read(ctx)
	if err != nil || policy.StartsPaused || policy.DrainingHosts["linux"] || policy.DrainingHosts["mac"] {
		t.Fatal("provider failure paused independent hosts", err)
	}
}
