package main

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

func TestMonitoringHistory(t *testing.T) {
	ctx := t.Context()
	db, err := scheduler.OpenStore(ctx, filepath.Join(t.TempDir(), "pilot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
INSERT INTO vm_instances(instance_id,provider_id,cluster_scope,external_id,node,resource_pool,pool_id,pool_revision,template_revision,generation,owner_id,state,desired_state,deadline,guest_bound_at,template_checked_at,template_result)
VALUES('a','internal','s','301','n','pool','first',1,'rev',1,'owner','deleted','deleted',1,620000,625000,'Passed'),
('b','kvm','s','302','n','pool','second',1,'rev',1,'owner','unknown','running',1,NULL,610000,'Failed'),
('c','old','s','303','n','pool','second',1,'rev',1,'owner','deleted','deleted',1,NULL,NULL,'');
INSERT INTO vm_operations(request_id,instance_id,generation,action,parameter_hash,started_at,finished_at,attempts,result)
VALUES('1','a',1,'pilot-clone',X'00',350000,410000,1,'verified'),
('2','a',1,'pilot-start',X'00',500000,503000,1,'verified'),
('3','a',1,'pilot-stop',X'00',800000,812000,1,'failed'),
('4','a',1,'pilot-force-stop',X'00',820000,827000,1,'verified'),
('5','a',1,'pilot-delete',X'00',830000,844000,1,'verified'),
('6','b',1,'pilot-clone',X'00',10000,NULL,1,NULL),
('7','c',1,'pilot-delete',X'00',10000,30000,1,'verified');
UPDATE vm_operations SET clone_plan='{"Target":{"Cores":4,"MemoryMiB":8192,"DiskGiB":32}}' WHERE request_id='6';
INSERT INTO reservations(id,host,generation,installation,organization,profile,phase,changed_at,actual_repository,actual_job)
VALUES('res','vm:a',1,10,'org','general','closed',790000,20,33);
INSERT INTO assignment_history(assignment_id,at,phase,reason,runner_id,job_id)
VALUES('res',630000,'requesting','',0,0),('res',637000,'registered','',42,0),('res',644000,'registered','',42,33);
`)
	if err != nil {
		t.Fatal(err)
	}
	r := monitorReport{At: 4000000, Hours: 1, Pools: map[string]*monitorGroup{}, Providers: map[string]*monitorGroup{}}
	cfg := pool.Catalog{"first": {{Kind: "proxmox", Connection: provider.Connection{ID: "lab"}}, {Kind: "libvirt", Connection: provider.Connection{ID: "new"}}}}
	l := defaultMonitorLimits()
	l.Errors = 2
	if err = r.collect(ctx, db, nil, cfg, l); err != nil {
		t.Fatal(err)
	}
	g := r.Total
	if len(r.Providers) != 2 || r.Providers["lab"] == nil || len(r.Pools) != 2 || !r.JobsUnavailable || g.Active != 1 || g.OldestInstance != "b" || g.CapacityUnknown || g.CPUs != 4 || g.DiskGiB != 32 || g.MemoryMiB != 8192 || g.Unresolved != 1 || g.Pending != 1 || g.OldestMS != 3990000 || g.OperationErrors != 1 || g.ProbeErrors != 1 || len(g.Recent) != 2 || g.Recent[0].Assignment != "res" || g.Recent[0].Job != 33 || !slices.Equal(g.Warnings, []string{"Unresolved", "Pending", "Errors"}) {
		t.Fatalf("%+v", r)
	}
	for key, ms := range map[string]int64{"Clone": 60000, "Boot": 120000, "JIT": 7000, "Cleanup": 44000} {
		if d := r.Providers["lab"].Durations[key]; d.Count != 1 || d.P95 != ms {
			t.Fatal(key, d)
		}
	}
}

func TestMonitoringPercentiles(t *testing.T) {
	var g monitorGroup
	for n := int64(1); n <= 20; n++ {
		g.add(vmSample{state: "deleted"}, github.JobTiming{Created: 100, Started: 100 + n*1000, Completed: 30000, Failed: true}, 10, 40000)
	}
	g.duration("Boot", 0, 200, 0, 500)
	g.duration("Boot", 400, 200, 0, 500)
	g.duration("Boot", 100, 200, 201, 500)
	g.duration("Boot", 100, 600, 0, 500)
	g.finish(monitorLimits{Wait: 18})
	if len(g.Durations) != 2 || g.Durations["Wait"] != (distribution{Count: 20, Average: 10500, P95: 19000, Max: 20000, Warning: true}) || g.JobErrors != 20 || len(g.Recent) != 10 || !slices.Equal(g.Warnings, []string{"Wait"}) {
		t.Fatalf("%+v", g)
	}
}

func TestMonitorSettings(t *testing.T) {
	m := webPoolServer(t, false)
	get := func(tab string) *vmView {
		return m.view(httptest.NewRequest("GET", "/admin/configuration?section=infrastructure&tab="+tab, nil)).Infrastructure
	}
	v := get("monitoring&hours=168")
	if v.Monitoring == nil || v.Monitoring.Hours != 168 || v.Thresholds != defaultMonitorLimits() || get("instances").Monitoring != nil {
		t.Fatal(v)
	}
	req := httptest.NewRequest("POST", "/api/admin/configuration", nil)
	req.PostForm = url.Values{"action": {"infra-monitor"}, "name": {"monitoring"}, "version": {"0"}, "revision": {strconv.Itoa(m.revision)}, "infra_revision": {strconv.Itoa(v.Revision)}, "wait": {"0"}, "clone": {"50"}, "boot": {"60"}, "jit": {"15"}, "job": {"604801"}, "cleanup": {"60"}, "pending": {"300"}, "errors": {"2"}}
	save := func() error { return m.change(httptest.NewRecorder(), req) }
	if err := save(); err != errMonitorLimits {
		t.Fatal(err)
	}
	req.PostForm.Set("job", "5000")
	req.PostForm.Add("job", "100")
	if err := save(); err != errVMInvalid {
		t.Fatal(err)
	}
	req.PostForm.Set("job", "5000")
	active := m.active.Load()
	if err := save(); err != nil {
		t.Fatal(err)
	}
	if err := save(); err != errVMConflict {
		t.Fatal("stale edit", err)
	}
	var raw []byte
	var cfg managedConfig
	if err := m.db.QueryRow("SELECT body FROM managed_config WHERE id=1").Scan(&raw); err != nil || json.Unmarshal(raw, &cfg) != nil || cfg.Monitoring == nil || cfg.Monitoring.Wait != 0 || cfg.Monitoring.Job != 5000 || get("monitoring&hours=77").Thresholds != *cfg.Monitoring || active != m.active.Load() {
		t.Fatal(err, cfg.Monitoring)
	}
}

func TestMonitoringBeyondInstanceList(t *testing.T) {
	ctx := t.Context()
	db, err := scheduler.OpenStore(ctx, filepath.Join(t.TempDir(), "pilot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
WITH RECURSIVE seq(id) AS (SELECT 1 UNION ALL SELECT id+1 FROM seq WHERE id<250)
INSERT INTO vm_instances(instance_id,provider_id,cluster_scope,external_id,node,resource_pool,pool_id,pool_revision,template_revision,generation,owner_id,state,desired_state,deadline)
SELECT id,'lab','lab',id,'node','pool','linux',1,'rev',1,'owner','deleted','deleted',1 FROM seq;
INSERT INTO vm_operations(request_id,instance_id,generation,action,parameter_hash,started_at,finished_at,attempts,result)
SELECT instance_id,instance_id,1,'pilot-clone',X'00',1000,2000,1,'verified' FROM vm_instances;`)
	if err != nil {
		t.Fatal(err)
	}
	r := monitorReport{Hours: 1, At: 3600000, Pools: map[string]*monitorGroup{}, Providers: map[string]*monitorGroup{}}
	if err = r.collect(ctx, db, nil, nil, defaultMonitorLimits()); err != nil || r.Total.Durations["Clone"].Count != 250 || r.Providers["lab"].Durations["Clone"].P95 != 1000 {
		t.Fatal(err, r.Total)
	}
}
