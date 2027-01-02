package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

type aclFixture struct {
	granted, lose, failDelete, broad, propagate atomic.Bool
	writes                                      atomic.Int32
}

func (f *aclFixture) handle(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") != "PVEAPIToken=acl@pve!bootstrap=acl-secret" {
		return false
	}
	var data any
	switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api2/json") {
	case "GET /access/roles":
		priv := "VM.GuestAgent.FileRead"
		if f.broad.Load() {
			priv += ",VM.GuestAgent.FileWrite"
		}
		data = []any{map[string]string{"roleid": "RunrsGuestRead", "privs": priv}}
	case "GET /access/permissions":
		if r.URL.Query().Get("path") != "/vms/301" {
			t.Error("wrong path")
		}
		data = map[string]any{"/vms/301": map[string]int{"Permissions.Modify": 0}}
	case "GET /access/acl":
		rows := []any{map[string]any{"path": "/vms/302", "type": "token", "ugid": "test@pve!pilot", "roleid": "RunrsGuestRead", "propagate": 1}}
		if f.granted.Load() {
			rows = append(rows, map[string]any{"path": "/vms/301", "type": "token", "ugid": "test@pve!pilot", "roleid": "RunrsGuestRead", "propagate": f.propagate.Load()})
		}
		data = rows
	case "PUT /access/acl":
		if r.ParseForm() != nil || r.URL.RawQuery != "" {
			t.Error("invalid ACL write")
		}
		form := r.PostForm
		remove := form.Get("delete") == "1"
		if form.Get("tokens") != "test@pve!pilot" || form.Get("roles") != "RunrsGuestRead" || form.Get("propagate") != "0" || form.Get("path") != "/vms/301" || remove && len(form) != 5 || !remove && len(form) != 4 {
			t.Errorf("unexpected ACL form %v", form)
		}
		f.writes.Add(1)
		if remove && f.failDelete.Load() {
			w.WriteHeader(503)
			return true
		}
		f.granted.Store(!remove)
		if f.lose.Swap(false) {
			w.WriteHeader(503)
			return true
		}
	default:
		t.Error("unexpected ACL request", r.URL.Path)
	}
	json.NewEncoder(w).Encode(map[string]any{"data": data})
	return true
}

func testGuestAccess(t *testing.T, dir string, plan proxmox.Preview, ca, endpoint string, f *aclFixture) {
	t.Helper()
	ctx := t.Context()
	p := vmProvider{vmDetails: vmDetails{Name: "pve", Scope: "a", Endpoint: endpoint, TokenID: plan.TokenID, ACLTokenID: "acl@pve!bootstrap", VMID: 301, Revision: 1}, SecretRef: "runner", ACLSecretRef: "manager", CA: ca}
	if err := os.Mkdir(filepath.Join(dir, "provider-secrets"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, secret := range map[string]string{"runner": "pilot-secret", "manager": "acl-secret"} {
		if err := os.WriteFile(filepath.Join(dir, "provider-secrets", name), []byte(secret), 0600); err != nil {
			t.Fatal(err)
		}
	}
	runner, err := p.client(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	manager, err := p.aclClient(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	acl, err := proxmox.NewGuestACL(manager, runner, 301)
	if err != nil {
		t.Fatal(err)
	}
	open := func() pool.Clones {
		db, err := scheduler.OpenStore(ctx, filepath.Join(dir, "pilot.db"))
		if err != nil {
			t.Fatal(err)
		}
		return pool.Clones{DB: db, Now: time.Now}
	}
	j := open()
	defer func() { j.DB.Close() }()
	job, err := j.Pilot(ctx, "vm1")
	if err != nil {
		t.Fatal(err)
	}
	a := guestAccess{j.DB, acl, p, plan}
	pinned := proxmox.Machine{UUID: job.UUID, Volume: job.Volume, Digest: job.Digest}
	read := func(ctx context.Context) error {
		id, err := a.read(ctx, runner, pinned, func() error { return nil })
		if err == nil && id.UUID != job.UUID {
			t.Fatal("identity mismatch")
		}
		return err
	}
	f.broad.Store(true)
	if read(ctx) == nil || f.writes.Load() != 0 {
		t.Fatal("accepted overprivileged role")
	}
	f.broad.Store(false)
	f.granted.Store(true)
	if read(ctx) == nil || f.writes.Load() != 0 {
		t.Fatal("touched existing access")
	}
	f.granted.Store(false)
	for range 2 {
		if err := read(ctx); err != nil || f.granted.Load() {
			t.Fatal("temporary access", err)
		}
	}
	if f.writes.Load() != 4 {
		t.Fatal("missing ACL changes")
	}
	f.lose.Store(true)
	if err := read(ctx); err == nil || f.granted.Load() {
		t.Fatal("lost PUT was not cleaned up")
	}
	f.failDelete.Store(true)
	if err := read(ctx); err == nil || !f.granted.Load() {
		t.Fatal("unconfirmed removal accepted")
	}
	if _, err := j.BeginPilotAction(ctx, job, "stop", provider.Lifecycle{}); err == nil {
		t.Fatal("power change allowed with open grant")
	}
	if err := j.DB.Close(); err != nil {
		t.Fatal(err)
	}
	j = open()
	m := poolServer(t)
	m.data = dir
	p.Locked = true
	m.config.Providers = map[string]vmProvider{"pve": p}
	f.failDelete.Store(false)
	f.propagate.Store(true)
	if m.recoverAccess(ctx, &j) == nil || !f.granted.Load() {
		t.Fatal("removed a changed ACL")
	}
	f.propagate.Store(false)
	if err := m.recoverAccess(ctx, &j); err != nil || f.granted.Load() {
		t.Fatal("recovery failed", err)
	}
	if pending, err := pendingAccess(ctx, j.DB, "vm1"); err != nil || pending {
		t.Fatal("stale grant", err)
	}
}
