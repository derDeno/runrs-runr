package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/admin"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/state"
)

func TestInfrastructureLifecycle(t *testing.T) { testWebPool(t, false, false) }
func TestAutomaticProxmoxRange(t *testing.T)   { testWebPool(t, true, false) }

func testSecrets(t *testing.T, data string, values map[string]string) {
	t.Helper()
	if values == nil {
		path := filepath.Join(t.TempDir(), "provider.key")
		if err := state.Keygen(data, path); err != nil {
			t.Fatal(err)
		}
		t.Setenv("RUNRS_PROVIDER_KEY_FILE", path)
	} else if err := state.UpdateSecrets(data, values); err != nil {
		t.Fatal(err)
	}
}

func webPoolServer(t *testing.T, automatic bool) *managedServer {
	testSecrets(t, t.TempDir(), nil)
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	http.DefaultTransport = releaseTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Path {
		case "/app/installations/100/access_tokens":
			body = `{"token":"fixture","expires_at":"2099-01-01T00:00:00Z"}`
		case "/orgs/lab/actions/runner-groups/10":
			body = `{"id":10,"visibility":"selected","allows_public_repositories":false}`
		case "/orgs/lab/actions/runner-groups/10/repositories":
			body = `{"total_count":1,"repositories":[{"id":123,"name":"test","full_name":"lab/test","private":true}]}`
		default:
			return nil, errors.New("offline GitHub fixture")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	m := poolServer(t)
	if automatic {
		m.config.AgentOrigin = "https://agent.example.org"
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	credentials := github.Credentials{Name: "pilot", ClientID: "ci", WebhookSecret: "webhook-secret",
		PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(key)}))}
	m.config.Apps = []managedApp{{ManagedApp: github.ManagedApp{Credentials: credentials,
		Installations: []github.Installation{{ID: 100, RunnerGroupID: 10, Organization: "lab",
			Repositories: []github.Repository{{ID: 123, Name: "test"}}}}}}}
	if err = m.apply(t.Context(), m.config, "setup"); err != nil {
		t.Fatal(err)
	}
	return m
}
func TestProxmoxTemplateTrial(t *testing.T)           { testWebPool(t, true, true) }
func TestDynamicProxmoxPlacement(t *testing.T)        { testWebPoolMode(t, true, false, true) }
func testWebPool(t *testing.T, automatic, trial bool) { testWebPoolMode(t, automatic, trial, false) }
func testWebPoolMode(t *testing.T, automatic, trial, dynamic bool) {
	m := webPoolServer(t, automatic)
	const secret = "private-provider-value"
	var denied atomic.Bool
	var posts atomic.Int32
	var collision, extraStorage atomic.Bool
	var second atomic.Int32
	var acl aclFixture
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if automatic && acl.handle(t, w, r) {
			return
		}
		if r.Method == "POST" && r.URL.Path == "/api2/json/nodes/n1/qemu/900/clone" {
			posts.Add(1)
			if r.ParseForm() != nil {
				t.Error("form")
			}
			id := r.PostForm.Get("newid")
			if automatic && id == "302" {
				second.Add(1)
			}
			if dynamic {
				if (id != "301" && id != "304") || r.PostForm.Get("storage") != map[string]string{"301": "local", "304": "other"}[id] || r.PostForm.Get("full") != "1" {
					t.Error("wrong placement", id)
				}
			} else if (!automatic && id != "301" || automatic && id != "302" && id != "303") || r.PostForm.Get("full") != "1" {
				t.Error("wrong clone plan")
			}
			w.WriteHeader(503)
			return
		}
		if r.Method != "GET" || r.Header.Get("Authorization") != "PVEAPIToken=test@pve!pilot="+secret {
			t.Error("unexpected provider request")
			w.WriteHeader(403)
			return
		}
		var out any
		switch strings.TrimPrefix(r.URL.Path, "/api2/json") {
		case "/version":
			out = map[string]string{"version": "9.1.1"}
		case "/nodes":
			out = []any{map[string]any{"node": "n1", "status": "online", "cpu": 0.75, "mem": 4 << 30, "maxcpu": 8, "maxmem": 32 << 30}}
		case "/pools":
			out = []any{map[string]string{"poolid": "lab"}}
		case "/access/permissions":
			p := r.URL.Query().Get("path")
			rights := map[string]int{"Sys.Audit": 1, "Pool.Audit": 1, "VM.Audit": 1, "VM.Allocate": 1, "VM.Config.CPU": 1, "VM.Config.Network": 1, "VM.Config.Memory": 1, "VM.Config.Disk": 1, "VM.Config.Options": 1, "VM.PowerMgmt": 1, "SDN.Use": 1, "Datastore.AllocateSpace": 1, "Datastore.Audit": 1}
			if p == "/vms/900" {
				rights = map[string]int{"VM.Clone": 1, "VM.Audit": 1}
				if denied.Load() {
					delete(rights, "VM.Clone")
				}
			}
			out = map[string]any{p: rights}
		case "/cluster/resources":
			out = []any{map[string]any{"vmid": 900, "node": "n1", "type": "qemu", "template": 1, "status": "stopped"}}
			if collision.Load() {
				out = append(out.([]any), map[string]any{"vmid": 301, "node": "n1", "type": "qemu", "status": "running"})
			}
		case "/cluster/nextid":
			out, _ = strconv.Atoi(r.URL.Query().Get("vmid"))
			if r.URL.Query().Get("vmid") == "" {
				out = 301
			}
		case "/nodes/n1/capabilities/qemu/cpu":
			out = []any{map[string]string{"name": "host"}}
		case "/nodes/n1/storage":
			out = []any{map[string]any{"storage": "local", "content": "images", "active": 1, "enabled": 1, "avail": 64 << 30}}
			if dynamic && extraStorage.Load() {
				out = append(out.([]any), map[string]any{"storage": "other", "content": "images", "active": 1, "enabled": 1, "avail": 64 << 30})
			}
		case "/nodes/n1/network":
			out = []any{map[string]any{"iface": "vmbr1", "type": "bridge", "active": 1}}
		case "/nodes/n1/qemu/900/config":
			out = map[string]any{"template": 1, "digest": strings.Repeat("a", 40), "scsi0": "local:base-900-disk-0,size=16G", "net0": "virtio=foo,bridge=vmbr1", "description": secret}
		default:
			t.Error(r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"data": out})
	}))
	defer srv.Close()
	call := func(action, name string, version int, fields url.Values, want error) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/admin/configuration", nil)
		r.PostForm = url.Values{"action": {"infra-" + action}, "name": {name}, "version": {strconv.Itoa(version)}, "revision": {strconv.Itoa(m.revision)}, "infra_revision": {strconv.Itoa(m.config.InfraRevision)}}
		for k, v := range fields {
			r.PostForm[k] = v
		}
		res := httptest.NewRecorder()
		err := m.change(res, r)
		if want == nil && err != nil || want != nil && (err == nil || want.Error() != err.Error()) {
			t.Fatalf("%s: %v, want %v", action, err, want)
		}
		if action == "inventory" && want == nil {
			var result struct {
				Targets []struct {
					TemplateID, FreeGiB int
					Bridge              string
				}
				NextVMID int
			}
			if json.Unmarshal(res.Body.Bytes(), &result) != nil || result.NextVMID != 301 || denied.Load() && len(result.Targets) != 0 || !denied.Load() && (len(result.Targets) != 1 || result.Targets[0].TemplateID != 900 || result.Targets[0].FreeGiB != 64 || result.Targets[0].Bridge != "vmbr1") {
				t.Fatal("unexpected inventory", result)
			}
		}
		if strings.Contains(res.Body.String(), secret) || strings.Contains(res.Body.String(), "acl-secret") {
			t.Fatal("secret in response")
		}
	}
	fields := url.Values{"endpoint": {srv.URL}, "token_id": {"test@pve!pilot"}, "token": {secret}, "ca": {string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))}, "scope": {"lab"}, "node": {"n1"}, "storage": {"local"}, "bridge": {"vmbr1"}, "resource_pool": {"lab"}, "template_id": {"900"}, "vmid": {"301"}, "disk_limit": {"32"}, "vlan": {"0"}, "arch": {"amd64"}, "runner_version": {"2.339.1"}, "agent_version": {"devel"}, "pve_version": {"9.1.1"}}
	if automatic {
		fields.Set("last_vmid", "317")
		call("provider", "pve", 0, fields, errVMInvalid)
		fields.Set("last_vmid", "303")
		fields.Set("acl_token_id", "test@pve!pilot")
		fields.Set("acl_token", "acl-secret")
		call("provider", "pve", 0, fields, errVMRole)
		fields.Set("acl_token_id", "acl@pve!bootstrap")
	}
	call("provider", "pve", 0, fields, nil)
	query := url.Values{"kind": {"proxmox"}, "endpoint": {srv.URL}, "token_id": {"test@pve!pilot"}}
	before := m.revision
	call("inventory", "pve", 1, query, nil)
	denied.Store(true)
	call("inventory", "pve", 1, query, nil)
	denied.Store(false)
	query.Set("system_ca", "yes")
	call("inventory", "pve", 1, query, errVMCheck)
	query.Del("system_ca")
	query.Set("endpoint", "https://other.invalid")
	call("inventory", "pve", 1, query, errVMCheck)
	query.Set("acl_token", "unexpected")
	call("inventory", "pve", 1, query, errVMInvalid)
	if m.revision != before || posts.Load() != 0 {
		t.Fatal("inventory changed configuration")
	}
	saved := m.config.Providers["pve"]
	path := filepath.Join(m.data, "provider-secrets.enc")
	info, err := os.Stat(path)
	rawVault, readErr := os.ReadFile(path)
	if err != nil || info.Mode().Perm() != 0600 || readErr != nil || strings.Contains(string(rawVault), secret) || strings.Contains(string(rawVault), "acl-secret") {
		t.Fatal("unprotected provider secrets")
	}
	if automatic {
		if saved.SecretRef == saved.ACLSecretRef {
			t.Fatal("shared ACL reference")
		}
		raw, _ := json.Marshal(m.infrastructure(t.Context()))
		if strings.Contains(string(raw), saved.ACLSecretRef) || strings.Contains(string(raw), "acl-secret") {
			t.Fatal("ACL secret exposed")
		}
		acl.broad.Store(true)
		call("provider-check", "pve", 1, nil, errVMRole)
		acl.broad.Store(false)
	}
	fields.Del("token")
	fields.Set("endpoint", "https://other.invalid")
	call("provider", "pve", 1, fields, errors.New("Enter a new token when changing the endpoint, token ID or CA."))
	call("provider-check", "pve", 0, nil, errVMConflict)
	call("provider-approve", "pve", 1, nil, errVMProvider)
	denied.Store(true)
	call("provider-check", "pve", 1, nil, errVMRights)
	denied.Store(false)
	call("provider-check", "pve", 1, nil, nil)
	if trial {
		call("provider-manifest", "pve", 1, url.Values{"min_cpu": {"2"}, "min_ram": {"2048"}, "min_disk": {"20"}, "free_disk": {"1024"}, "curl": {"yes"}}, nil)
		call("provider-check", "pve", 2, nil, nil)
		call("provider-approve", "pve", 2, nil, errTrial)
		form := url.Values{"provider": {"pve"}, "installation": {"100"}, "group": {"10"}, "label": {"rr-vm-medium"}, "cores": {"2"}, "memory": {"4096"}, "disk": {"32"}, "max_instances": {"1"}, "max_creating": {"1"}, "min_ready": {"0"}, "clone_seconds": {"900"}, "idle_seconds": {"30"}, "automatic": {"yes"}, "template_test": {"yes"}}
		call("preview", "medium", 0, form, nil)
		call("activate", "medium", 1, nil, nil)
		if err := m.policy.Change(t.Context(), control.Audit{Actor: "admin", Action: "resume"}, func(s *control.Settings) error { s.StartsPaused = false; return nil }); err != nil {
			t.Fatal(err)
		}
		collision.Store(true)
		worker := m.scaleGroups(m.active.Load())["lab"][0]
		if err := worker.tick(t.Context()); err == nil {
			t.Fatal("expected uncertain clone")
		}
		check := m.latestTrial(t.Context(), worker.p)
		if check == nil || check.State != "quarantined" || posts.Load() != 1 {
			t.Fatal("lost trial", check, posts.Load())
		}
		if err := worker.tick(t.Context()); err != nil || posts.Load() != 1 {
			t.Fatal("repeated uncertain clone", err)
		}
		return
	}
	call("provider-approve", "pve", 1, nil, nil)
	budget := url.Values{"instances": {"2"}, "creating": {"3"}, "cpus": {"4"}, "memory": {"8192"}, "disk": {"64"}, "ips": {"2"}}
	call("budget", "pve", 1, budget, errVMInvalid)
	budget.Set("creating", "2")
	call("budget", "pve", 1, budget, nil)
	form := url.Values{"provider": {"pve"}, "installation": {"100"}, "group": {"10"}, "label": {"rr-linux"}, "cores": {"2"}, "memory": {"4096"}, "disk": {"32"}, "max_instances": {"1"}, "max_creating": {"1"}, "min_ready": {"0"}, "clone_seconds": {"900"}}
	call("preview", "medium", 0, form, errVMRoute)
	form.Set("label", "rr-vm-medium")
	form.Set("sudo", "true")
	call("preview", "medium", 0, form, errVMInvalid)
	form.Del("sudo")
	form.Set("sockets", "4")
	call("preview", "medium", 0, form, errVMInvalid)
	form.Set("sockets", "2")
	form.Set("cpu_model", "host")
	form.Set("lifetime_seconds", "600")
	call("preview", "medium", 0, form, errVMInvalid)
	form.Del("lifetime_seconds")
	if automatic {
		form.Set("automatic", "yes")
		form.Set("idle_seconds", "60")
		form.Set("max_creating", "2")
		form.Set("max_instances", "4")
		call("preview", "medium", 0, form, errVMInvalid)
		form.Set("max_instances", "2")
		form.Set("min_ready", "2")
		form.Set("priority", "101")
		call("preview", "medium", 0, form, errVMInvalid)
		form.Set("priority", "72")
		form.Set("lifetime_seconds", "86400")
		form.Set("pickup_seconds", "90")
		form.Set("job_seconds", "bad")
		call("preview", "medium", 0, form, errVMInvalid)
		form.Set("job_seconds", "3000")
		if dynamic {
			extraStorage.Store(true)
			fields.Set("endpoint", srv.URL)
			fields.Set("token", secret)
			fields.Set("storage", "other")
			fields.Set("vmid", "304")
			fields.Set("last_vmid", "304")
			call("provider", "west", 0, fields, nil)
			call("provider-check", "west", 1, nil, nil)
			call("provider-approve", "west", 1, nil, nil)
			form.Set("extra_providers", "west")
			form.Set("max_instances", "4")
		}
	}
	call("preview", "medium", 0, form, nil)
	if automatic {
		request := httptest.NewRequest("POST", "/admin/cache", nil)
		request.PostForm = url.Values{"action": {"settings"}, "revision": {strconv.Itoa(m.revision)}, "origin": {"https://mirror.test"}, "pool.medium": {"invalid"}}
		if m.cacheAction(request, &cacheView{}) == nil {
			t.Fatal("accepted unknown mode")
		}
		request.PostForm.Set("pool.medium", "required")
		if err := m.cacheAction(request, &cacheView{}); err != nil {
			t.Fatal(err)
		}
		var raw []byte
		if err := m.db.QueryRow("SELECT body FROM managed_config WHERE id=1").Scan(&raw); err != nil {
			t.Fatal(err)
		}
		saved, err := loadManagedConfig(raw)
		if err != nil || saved.guestCache("medium").Mode != "required" || saved.guestCache("medium").Origin != "https://mirror.test" || saved.cacheFor("medium") != "" {
			t.Fatal("cache policy lost or leaked", err)
		}
	}
	call("activate", "medium", 1, nil, nil)
	call("pause", "medium", 1, nil, errVMConflict)
	call("pause", "medium", 2, nil, nil)
	call("activate", "medium", 3, nil, nil)
	item, _ := m.config.Pools.Current("medium")
	machine := url.Values{"instance": {item.InstanceID}, "operation": {"clone"}}
	if automatic {
		call("machine", "medium", 4, machine, errVMConflict)
		worker := realPool{m: m, a: m.active.Load(), p: m.config.Providers["pve"], item: item, name: "medium", revision: 4}
		if item.Priority != 72 {
			t.Fatal("priority lost")
		}
		if !dynamic {
			testRestoreReview(t, m, &collision)
		}
		if err := worker.tick(t.Context()); err != nil || posts.Load() != 0 {
			t.Fatal("started while paused", err)
		}
		if err := m.policy.Change(t.Context(), control.Audit{Actor: "admin", Action: "resume"}, func(s *control.Settings) error { s.StartsPaused = false; return nil }); err != nil {
			t.Fatal(err)
		}
		if dynamic {
			limits := url.Values{"cpu_percent": {"101"}, "reserve_mib": {"1024"}, "require_fresh": {"yes"}}
			call("node-limits", "nodes", 0, limits, errNodeLimits)
			limits.Set("cpu_percent", "75")
			call("node-limits", "nodes", 0, limits, nil)
			if err := worker.tick(t.Context()); err != nil || posts.Load() != 0 {
				t.Fatal("scheduled without telemetry", err)
			}
			m.sampleNodes(t.Context())
			nodes := m.nodes(t.Context())
			if len(nodes) != 1 || !nodes[0].Fresh || nodes[0].Load.FreeMiB != 28672 || nodes[0].Load.CPUPercent != 75 {
				t.Fatal(nodes)
			}
			if err := worker.tick(t.Context()); err != nil || posts.Load() != 0 {
				t.Fatal("overloaded node accepted", err)
			}
			limits.Set("cpu_percent", "90")
			call("node-limits", "nodes", 0, limits, nil)
			call("maintain", "west", 1, nil, nil)
			if err := worker.tick(t.Context()); err != nil || posts.Load() != 0 {
				t.Fatal("maintenance bypass via alias", err)
			}
			if err := worker.guardNew(t.Context()); err != errNode {
				t.Fatal("stale worker", err)
			}
			call("reopen", "pve", 1, nil, nil)
		}
		collision.Store(!dynamic)
		if err := worker.tick(t.Context()); err == nil {
			t.Fatal("missed lost clone responses")
		}
		if dynamic {
			rows, err := members(t.Context(), worker.a.clones, "medium")
			if err != nil || len(rows) != 2 || rows[0].placement == rows[1].placement || posts.Load() != 2 {
				t.Fatal("lost placement", rows, err, posts.Load())
			}
			for _, row := range rows {
				if map[string]int{"pve": 301, "west": 304}[row.placement] != row.vmid {
					t.Fatal(row)
				}
			}
			_ = worker.tick(t.Context())
			if posts.Load() != 2 {
				t.Fatal("retried uncertain clone")
			}
			// The first VMID is now occupied. Planning a replacement is read only.
			collision.Store(true)
			form.Set("memory", "3072")
			call("update-preview", "medium", 4, form, nil)
			call("discard-update", "medium", 4, nil, nil)
			fields.Set("storage", "local")
			fields.Set("vmid", "305")
			fields.Set("last_vmid", "307")
			call("provider", "future", 0, fields, nil)
			call("provider-check", "future", 1, nil, nil)
			call("provider-approve", "future", 1, nil, nil)
			form.Set("provider", "future")
			call("update-preview", "medium", 4, form, nil)
			call("rollout", "medium", 4, nil, nil)
			updated := m.scaleGroups(m.active.Load())["lab"][0]
			if err = updated.tick(t.Context()); err != nil || posts.Load() != 2 {
				t.Fatal("mutated uncertain guests", err)
			}
			trial := updated.item.Targets()[0]
			trial.TemplateTest = true
			trial.Label = "rr-vm-isolated-test"
			snapshot, err := m.copyConfig(m.revision)
			if err != nil {
				t.Fatal(err)
			}
			snapshot.Pools["isolated"] = append(snapshot.Pools["isolated"], trial)
			if err := snapshot.routeAllowed("medium", updated.item); err != errVMRoute {
				t.Fatal("active trial released", err)
			}
			trial.Enabled = false
			snapshot.Pools["isolated"][0] = trial
			if err := snapshot.routeAllowed("medium", updated.item); err != nil {
				t.Fatal("paused trial blocked production", err)
			}
			if err := snapshot.routeAllowed("isolated", trial); err != errVMRoute {
				t.Fatal("trial could reclaim active range", err)
			}
			if updated.item.VMID != 305 {
				t.Fatal("range not switched")
			}
			conflict := item.Targets()[0]
			conflict.Label = "rr-vm-conflicting"
			if err := m.config.routeAllowed("another", conflict); err != errVMRoute {
				t.Fatal("released retiring VMIDs", err)
			}
			entries, ok := updated.inspect(t.Context(), true)
			if ok || len(entries) < 3 {
				t.Fatal("missing old range inspection", entries)
			}
			pinned, err := m.placementFor(t.Context(), worker.a.clones, updated.item, "medium", rows[0].id)
			if err != nil || pinned.Resources.MemoryMiB != 4096 {
				t.Fatal("lost old approval", err)
			}
			if _, _, err = boundInstance(t.Context(), worker.a.clones, m.config.Providers[pinned.Connection.ID], "medium", pinned, rows[0].id); err != nil {
				t.Fatal(err)
			}
			return
		}
		if posts.Load() != 2 || second.Load() != 1 {
			t.Fatalf("expected 302 and 303 once, got %d posts (%d for 302)", posts.Load(), second.Load())
		}
		rows, err := members(t.Context(), worker.a.clones, "medium")
		if err != nil || len(rows) != 2 {
			t.Fatal(rows, err)
		}
		used, e := worker.a.clones.ClusterUsage(t.Context(), worker.p.Scope)
		if e != nil || used != m.config.ClusterBudgets[worker.p.Scope] || used.Instances != 2 {
			t.Fatal(used, e)
		}
		if _, err := worker.a.clones.DB.Exec("UPDATE vm_instances SET cache_mode='required',cache_result='Playwright cache unreachable',cache_decision='blocked',cache_checked_at=? WHERE instance_id=?", time.Now().UnixMilli(), rows[0].id); err != nil {
			t.Fatal(err)
		}
		t.Setenv("RUNRS_CACHE_ADMIN", "")
		response := httptest.NewRecorder()
		m.cachePage(response, httptest.NewRequest("GET", "/api/admin/cache", nil))
		var page cacheView
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || page.GuestStats["medium"].Blocked != 1 || page.Pools["medium"] != "required" {
			t.Fatal("missing cache status", err)
		}
		if entries, ok := worker.inspect(t.Context(), true); ok || len(entries) != 3 {
			t.Fatal("quarantine missed", entries)
		}
		for _, v := range rows {
			if v.state != "quarantined" {
				t.Fatal(v)
			}
			if _, _, err := boundInstance(t.Context(), worker.a.clones, worker.p, "medium", item, v.id); err != nil {
				t.Fatal(err)
			}
			changed := item
			changed.Resources.CPUs++
			if _, _, err := boundInstance(t.Context(), worker.a.clones, worker.p, "medium", changed, v.id); err == nil {
				t.Fatal("accepted changed hardware")
			}
		}
		if err := worker.tick(t.Context()); err != nil || posts.Load() != 2 {
			t.Fatal("resubmitted clone", err)
		}
		call("pause", "medium", 4, nil, nil)
		if err := worker.guard(t.Context()); err == nil {
			t.Fatal("stale worker allowed")
		}
		return
	}
	call("machine", "medium", 4, machine, errors.New("Enable the pool, installation and scheduling before starting."))
	if posts.Load() != 0 {
		t.Fatal("unexpected mutation during preview or scheduling pause")
	}
	if err := m.policy.Change(t.Context(), control.Audit{Actor: "admin", Action: "resume"}, func(s *control.Settings) error { s.StartsPaused = false; return nil }); err != nil {
		t.Fatal(err)
	}
	incomplete := errors.New("VM operation incomplete. Refresh the instance and check its task before continuing.")
	call("machine", "medium", 4, machine, incomplete)
	call("machine", "medium", 4, machine, incomplete)
	if posts.Load() != 1 {
		t.Fatal("clone resubmitted")
	}
	call("drain", "medium", 4, nil, nil)
	call("provider-lock", "pve", 1, nil, nil)
	call("activate", "medium", 5, nil, errVMProvider)
	view := m.view(httptest.NewRequest("GET", "/api/admin/configuration?section=infrastructure", nil))
	if len(view.Infrastructure.Instances) != 1 || view.Infrastructure.Instances[0].State != "quarantined" || len(view.Infrastructure.Providers["pve"].Permissions) == 0 {
		t.Fatal("missing instance or permission report")
	}
	raw, _ := json.Marshal(view)
	if view.Title != "Infrastructure" || !view.Infrastructure.Pools["medium"].Draining ||
		strings.Contains(string(raw), secret) || strings.Contains(string(raw), saved.SecretRef) ||
		strings.Contains(string(raw), "PRIVATE KEY") {
		t.Fatal("unsafe or incomplete view")
	}
	if err = m.db.QueryRow("SELECT body FROM managed_config").Scan(&raw); err != nil || strings.Contains(string(raw), secret) {
		t.Fatal("secret in setup.db", err)
	}
	if _, err := loadManagedConfig(raw); err != nil {
		t.Fatal(err)
	}
}

func TestInfrastructureWriteProtection(t *testing.T) {
	m := poolServer(t)
	if err := m.apply(t.Context(), m.config, "setup"); err != nil {
		t.Fatal(err)
	}
	s, err := admin.New(admin.Options{Observer: m.active.Load().observer, Store: m.policy, Managed: true, Origin: "https://admin.test", Access: m.access, Configure: http.HandlerFunc(m.configure), Authenticate: func(string, string) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	request := func(path string, cookie *http.Cookie, form string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "https://admin.test/api/"+path, strings.NewReader(form))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "https://admin.test")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	login := request("login", nil, "username=admin")
	if login.Code != 200 {
		t.Fatal(login.Code)
	}
	cookie := login.Result().Cookies()[0]
	if got := request("admin/configuration", cookie, "action=infra-ca&csrf=wrong"); got.Code != 403 {
		t.Fatal(got.Code)
	}
	cookie.Value = "expired"
	if got := request("admin/configuration", cookie, "action=infra-provider"); got.Code != 401 {
		t.Fatal(got.Code)
	}
}

func testRestoreReview(t *testing.T, m *managedServer, collision *atomic.Bool) {
	t.Helper()
	change := func() {
		if err := m.policy.Change(t.Context(), control.Audit{Actor: "statectl", Action: "restore"}, func(s *control.Settings) error { s.ProviderRestoreLock = true; s.StartsPaused = true; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	change()
	post := func(action, ticket string, want error) {
		t.Helper()
		r := httptest.NewRequest("POST", "/admin/configuration", nil)
		r.PostForm = url.Values{"action": {"infra-" + action}, "revision": {strconv.Itoa(m.revision)}, "infra_revision": {strconv.Itoa(m.config.InfraRevision)}, "ticket": {ticket}}
		if err := m.change(httptest.NewRecorder(), r); !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", action, err, want)
		}
	}
	post("release", "fake", errVMConflict)
	post("review", "", nil)
	if m.review == nil || !m.review.Ready {
		t.Fatal(m.review)
	}
	ticket := m.review.Token
	collision.Store(true)
	post("release", ticket, errVMConflict)
	post("review", "", nil)
	if len(m.review.Entries) != 1 || m.review.Entries[0].Reason != "Untracked VM" {
		t.Fatal(m.review)
	}
	change()
	post("release", m.review.Token, errVMConflict)
	post("review", "", nil)
	ticket = m.review.Token
	post("release", ticket, nil)
	history, err := m.policy.History(t.Context(), 1)
	if err != nil || len(history) != 1 || history[0].Action != "release infrastructure restore" || len(history[0].Detail) != 64 {
		t.Fatal(history, err)
	}
	post("release", ticket, errVMConflict)
	policy, err := m.policy.Read(t.Context())
	if err != nil || policy.ProviderRestoreLock || !policy.StartsPaused || len(m.recovery) != 1 {
		t.Fatal(policy, err)
	}
	collision.Store(false)
}
