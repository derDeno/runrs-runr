package main

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

func TestGuestDiagnosticsRetention(t *testing.T) {
	m := webPoolServer(t, false)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "diagnostics.db")
	db, err := scheduler.OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	old := m.active.Swap(&managedRuntime{clones: &pool.Clones{DB: db}})
	defer m.active.Store(old)
	now := time.Now()
	_, err = db.Exec(`
INSERT INTO vm_instances(instance_id,provider_id,cluster_scope,external_id,node,resource_pool,pool_id,pool_revision,template_revision,generation,owner_id,state,desired_state,deadline)
VALUES('vm-a','lab','s','301','n','pool','linux',1,'rev',1,'owner','deleted','deleted',1);
INSERT INTO reservations(id,host,generation,installation,organization,profile,phase,changed_at,actual_repository,actual_job,reason)
VALUES('rr-a','vm:vm-a',1,10,'org','general','closed',790000,20,33,'private-value');
INSERT INTO assignment_history(assignment_id,at,phase,reason,runner_id,job_id)
VALUES('rr-a',500000,'registered','Guest job time limit reached',44,33);`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("INSERT INTO vm_diagnostics(assignment_id,instance_id,generation,started_at,changed_at,flags,interrupted) VALUES('rr-a','vm-a',1,500000,?,19,0)", now.Add(-48*time.Hour).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	get := func(match string) *diagnosticView {
		r := httptest.NewRequest("GET", "/admin/configuration?section=infrastructure&tab=diagnostics&match="+url.QueryEscape(match), nil)
		return m.view(r).Infrastructure.Diagnostics
	}
	for _, match := range []string{"", "rr-a", "vm-a", "301", "33", "linux"} {
		d := get(match)
		if d == nil || d.Days != 14 || d.Revision != 1 || d.Unavailable || len(d.Entries) != 1 {
			t.Fatal(match, d)
		}
		e := d.Entries[0]
		if e.Exit != nil || !e.Incomplete || !e.TimedOut || !e.Checked || !e.Found || len(e.Categories) != 1 || e.Categories[0] != "disk" {
			t.Fatal(e)
		}
		raw, _ := json.Marshal(d)
		if strings.Contains(string(raw), "private-value") {
			t.Fatal("unfiltered reservation data")
		}
	}
	if len(get("rr-b").Entries) != 0 {
		t.Fatal("filter ignored")
	}
	r := httptest.NewRequest("POST", "/api/admin/configuration", nil)
	r.PostForm = url.Values{"action": {"infra-retention"}, "name": {"diagnostics"}, "version": {"0"}, "revision": {strconv.Itoa(m.revision)}, "infra_revision": {strconv.Itoa(m.config.InfraRevision)}, "policy_revision": {"1"}, "days": {"0"}}
	save := func() error { return m.change(httptest.NewRecorder(), r) }
	if err = save(); err != scheduler.ErrDiagnosticPolicy {
		t.Fatal(err)
	}
	r.PostForm.Set("days", "1")
	if err = save(); err != nil {
		t.Fatal(err)
	}
	if err = save(); err != scheduler.ErrDiagnosticPolicy {
		t.Fatal("stale policy", err)
	}
	if v := get(""); v.Days != 1 || v.Revision != 2 || len(v.Entries) != 0 {
		t.Fatal(v)
	}
	var count int
	if err = db.QueryRow("SELECT (SELECT count(*) FROM vm_diagnostics)+(SELECT count(*) FROM reservations)").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	_, err = db.Exec("INSERT INTO vm_diagnostics(assignment_id,instance_id,generation,started_at,changed_at,flags,interrupted) VALUES('rr-a','vm-a',1,500000,?,19,0)", now.Add(-48*time.Hour).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	r.PostForm.Set("policy_revision", "2")
	r.PostForm.Set("days", "90")
	if err = save(); err != nil || len(get("").Entries) > 0 {
		t.Fatal("expired entry reappeared", err)
	}
}

func TestGuestDiagnosticsBound(t *testing.T) {
	ctx := t.Context()
	db, err := scheduler.OpenStore(ctx, filepath.Join(t.TempDir(), "diag.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO vm_instances(instance_id,provider_id,cluster_scope,external_id,node,resource_pool,pool_id,pool_revision,template_revision,generation,owner_id,state,desired_state,deadline)
VALUES('v','p','s','1','n','pool','linux',1,'rev',1,'owner','deleted','deleted',1);
WITH RECURSIVE seq(id) AS (SELECT 1 UNION ALL SELECT id+1 FROM seq WHERE id<10002)
INSERT INTO reservations(id,host,generation,installation,organization,profile,phase,changed_at)
SELECT id,'vm:v',1,1,'org','general','closed',id FROM seq;
INSERT INTO vm_diagnostics(assignment_id,instance_id,generation,started_at,changed_at,flags,interrupted)
SELECT id,'v',1,changed_at,changed_at,0,1 FROM reservations;`)
	if err != nil {
		t.Fatal(err)
	}
	var total, oldest int
	if err = db.QueryRow("SELECT count(*),min(changed_at) FROM vm_diagnostics").Scan(&total, &oldest); err != nil || total != 10000 || oldest != 3 {
		t.Fatal(total, oldest, err)
	}
	if err = scheduler.PruneDiagnostics(ctx, db, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("SELECT count(*) FROM vm_diagnostics").Scan(&total); err != nil || total != 0 {
		t.Fatal(total, err)
	}
}
