package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/bootstrap/guest"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

func TestPilotLifecycle(t *testing.T) {
	for _, scenario := range []string{"normal", "expired start", "topology", "automatic ACL", "lost resize", "resume start", "failed shutdown", "disk remains", "lost visibility", "wrong uuid", "wrong volume", "snapshot", "running", "foreign disk", "changed digest", "missing capacity", "failed delete", "wrong task", "missing delete response"} {
		t.Run(scenario, func(t *testing.T) {
			const uuid = "aaaaaaaa-2222-3333-4444-555555555555"
			const vol = "local:vm-301-disk-0"
			const token = "test@pve!pilot"
			const base = "/nodes/n1/qemu/301"
			var mu sync.Mutex
			power := "stopped"
			size, cores, memory := 16, 2, 4096
			sockets, cpu := 1, ""
			digest := strings.Repeat("b", 40)
			destroyed := false
			task, kind := "", ""
			mutations := map[string]int{}
			pollError := false
			sourceDigest := strings.Repeat("a", 40)
			sourceMAC := "52:54:00:ab:cd:01"
			dir := t.TempDir()
			id, certificate, err := guest.New(uuid)
			if err != nil {
				t.Fatal(err)
			}
			var qgaMode string
			var acl aclFixture
			reads := 0
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if scenario == "automatic ACL" && acl.handle(t, w, r) {
					return
				}
				if r.Header.Get("Authorization") != "PVEAPIToken="+token+"=pilot-secret" {
					t.Error("wrong credentials")
				}
				path := strings.TrimPrefix(r.URL.Path, "/api2/json")
				var data any
				if r.Method != "GET" {
					mutations[path]++
					if mutations[path] != 1 || r.URL.RawQuery != "" || r.ParseForm() != nil {
						t.Error("unexpected repeated or malformed write")
					}
					f := r.PostForm
					switch r.Method + " " + path {
					case "PUT " + base + "/config":
						if scenario == "topology" {
							if f.Get("cpu") != "host" || f.Get("cores") != "2" || f.Get("sockets") != "2" || len(f) != 6 {
								t.Errorf("hardware: %v", f)
							}
							sockets, cpu = 2, "host"
						} else if f.Get("digest") != digest || f.Get("sockets") != "1" || f.Get("cores") != "4" || f.Get("memory") != "8192" || f.Get("onboot") != "0" || len(f) != 5 {
							t.Errorf("config %v", f)
						}
						digest = strings.Repeat("c", 40)
						cores, memory = 4, 8192
						json.NewEncoder(w).Encode(map[string]any{"data": nil})
						return
					case "PUT " + base + "/resize":
						if f.Get("digest") != digest || f.Get("disk") != "scsi0" || f.Get("size") != "32G" || len(f) != 3 {
							t.Errorf("resize %v", f)
						}
						digest = strings.Repeat("d", 40)
						size = 32
						kind = "resize"
						if scenario == "lost resize" {
							http.Error(w, "unavailable", 502)
							return
						}
					case "POST " + base + "/status/start":
						if size != 32 || cores != 4 || memory != 8192 {
							t.Error("started before ready")
						}
						power, kind = "running", "qmstart"
					case "POST " + base + "/status/shutdown":
						if f.Get("timeout") != "60" || len(f) != 1 {
							t.Error("unexpected shutdown options")
						}
						kind = "qmshutdown"
						if scenario != "failed shutdown" {
							power = "stopped"
						}
					case "POST " + base + "/status/stop":
						if scenario != "failed shutdown" {
							t.Error("unexpected forced stop")
						}
						power, kind = "stopped", "qmstop"
					case "DELETE " + base:
						if power != "stopped" || len(f) != 0 || r.ContentLength > 0 {
							t.Error("unsafe delete")
						}
						destroyed, kind = true, "qmdestroy"
						if scenario == "missing delete response" {
							http.Error(w, "lost", 502)
							return
						}
					default:
						t.Errorf("unexpected write %s %s", r.Method, path)
						http.Error(w, "bad", 400)
						return
					}
					task = fmt.Sprintf("UPID:n1:00000010:012345678:62123456:%s:301:%s:", kind, token)
					if scenario == "wrong task" {
						task = strings.Replace(task, ":301:", ":302:", 1)
					}
					data = task
				} else {
					switch path {
					case "/version":
						data = map[string]string{"version": "9.1.1"}
					case "/cluster/resources":
						guests := []any{map[string]any{"node": "n1", "type": "qemu", "vmid": 900, "template": 1, "status": "stopped"}}
						if !destroyed {
							guests = append(guests, map[string]any{"type": "qemu", "vmid": 301, "pool": "lab", "node": "n1", "status": power})
						}
						data = guests
					case "/cluster/nextid":
						if !destroyed || r.URL.Query().Get("vmid") != "301" {
							t.Error("unexpected VMID check")
						}
						data = 301
					case "/nodes/n1/qemu/900/config":
						data = map[string]any{"template": 1, "digest": sourceDigest, "net0": "virtio=" + sourceMAC + ",bridge=vmbr1"}
					case base + "/status/current":
						data = map[string]any{"vmid": 301, "status": power}
					case base + "/config":
						cfg := map[string]any{"name": "rr-test", "description": "owner=test", "digest": digest, "scsi0": fmt.Sprintf("%s,size=%dG", vol, size), "net0": "virtio=52:54:00:ab:cd:02,bridge=vmbr1", "cores": cores / sockets, "sockets": sockets, "cpu": cpu, "memory": memory, "smbios1": "uuid=" + uuid}
						if scenario == "wrong uuid" {
							cfg["smbios1"] = "uuid=bbbbbbbb-2222-3333-4444-555555555555"
						}
						if scenario == "wrong volume" {
							cfg["scsi0"] = "local:vm-301-disk-1,size=16G"
						}
						if scenario == "changed digest" {
							cfg["digest"] = strings.Repeat("f", 40)
						}
						data = cfg
					case base + "/snapshot":
						data = []any{map[string]string{"name": "current"}}
						if scenario == "snapshot" {
							data = []any{map[string]string{"name": "old"}}
						}
					case base + "/agent/file-read":
						if scenario == "automatic ACL" && !acl.granted.Load() {
							t.Error("read without temporary permission")
						}
						q := r.URL.Query()
						if q.Get("file") != bootstrap.File || q.Get("count") != "513" || q.Get("decode") != "0" || len(q) != 3 || qgaMode == "denied" || qgaMode == "unrestricted" {
							t.Error("unsafe QGA read")
						}
						reads++
						current := id
						if qgaMode == "wrong uuid" {
							current.UUID = "bbbbbbbb-2222-3333-4444-555555555555"
						}
						if qgaMode == "changed key" && reads == 2 {
							current, _, _ = guest.New(uuid)
						}
						raw, _ := json.Marshal(current)
						data = map[string]any{"content": base64.StdEncoding.EncodeToString(raw), "bytes-read": len(raw), "truncated": qgaMode == "truncated"}
					case "/access/permissions":
						p := r.URL.Query().Get("path")
						rights := map[string]int{"Datastore.Audit": 0, "VM.Config.Disk": 0}
						rights["VM.Audit"] = 0
						if p == "/vms/301" && qgaMode != "denied" && (scenario != "automatic ACL" || acl.granted.Load()) {
							rights["VM.GuestAgent.FileRead"] = 0
							if qgaMode == "unrestricted" {
								rights["VM.GuestAgent.Unrestricted"] = 0
							}
						}
						if destroyed && scenario == "lost visibility" {
							delete(rights, "VM.Config.Disk")
						}
						data = map[string]any{p: rights}
					case "/nodes/n1/storage/local/status":
						avail := int64(64 << 30)
						if scenario == "missing capacity" {
							avail = 0
						}
						data = map[string]any{"active": 1, "avail": avail}
					case "/nodes/n1/storage/local/content":
						if r.URL.Query().Get("vmid") != "301" || r.URL.Query().Get("content") != "images" {
							t.Error("bad disk filter")
						}
						owner := 301
						if scenario == "foreign disk" {
							owner = 999
						}
						data = []any{map[string]any{"volid": vol, "vmid": owner}}
						if destroyed && scenario != "disk remains" {
							data = []any{}
						}
					case "/nodes/n1/tasks/" + task + "/status":
						if kind == "qmstart" && (scenario == "resume start" || scenario == "expired start") && !pollError {
							pollError = true
							http.Error(w, "fail", 503)
							return
						}
						exit := "OK"
						if kind == "qmshutdown" && scenario == "failed shutdown" || kind == "qmdestroy" && scenario == "failed delete" {
							exit = "failed"
						}
						data = map[string]string{"upid": task, "node": "n1", "status": "stopped", "exitstatus": exit}
					default:
						t.Errorf("unknown read %s", path)
					}
				}
				json.NewEncoder(w).Encode(map[string]any{"data": data})
			}))
			defer srv.Close()
			ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
			cfg := pveConfig{Endpoint: srv.URL, TokenID: token, TokenFile: "token", CAFile: "ca",
				Target: proxmox.Target{Node: "n1", Bridge: "vmbr1", Storage: "local", Pool: "lab", TemplateID: 900, VMID: 301, DiskGiB: 32, Cores: 4, MemoryMiB: 8192},
				Pilot:  proxmox.Pilot{Owner: "test", InstanceID: "vm1", TestedVersion: "9.1.1", ClusterScope: "a", FirstVMID: 300, LastVMID: 399}}
			if scenario == "expired start" {
				cfg.Pilot.Lifecycle.Boot = 30
			}
			if scenario == "topology" {
				cfg.Target.Sockets = 2
				cfg.Target.CPUModel = "host"
			}
			if scenario == "resume start" {
				cfg.Pilot.Owner = "runrs"
				cfg.Pilot.FirstVMID, cfg.Pilot.LastVMID = 301, 301
			}
			body, _ := json.Marshal(cfg)
			for name, b := range map[string][]byte{"config": body, "token": []byte("pilot-secret"), "ca": ca} {
				if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
					t.Fatal(err)
				}
			}
			plan := proxmox.Preview{Pilot: cfg.Pilot, Target: cfg.Target, Endpoint: srv.URL + "/api2/json", TokenID: token, TrustBundleSHA256: fmt.Sprintf("%x", sha256.Sum256(ca)), Template: proxmox.Hardware{Digest: sourceDigest, DiskSlot: "scsi0", DiskBytes: 16 << 30, Sockets: 1}, Name: "rr-test", Description: "owner=test", Full: true, ResizePending: true}
			seedPilot(t, dir, plan, uuid, vol, digest)
			run := func(action, state string, fail bool) {
				t.Helper()
				var output bytes.Buffer
				approval := plan.Approval()
				if action == "status" {
					approval = ""
				}
				err := runProxmox(t.Context(), action, filepath.Join(dir, "config"), dir, approval, &output)
				var job pool.PilotClone
				if (err != nil) != fail || json.Unmarshal(output.Bytes(), &job) != nil || job.State != state {
					t.Fatalf("%s: %v, state %q, want %q", action, err, job.State, state)
				}
			}
			if scenario == "wrong uuid" || scenario == "wrong volume" || scenario == "changed digest" || scenario == "snapshot" || scenario == "foreign disk" || scenario == "running" {
				if scenario == "running" {
					mu.Lock()
					power = "running"
					mu.Unlock()
				}
				run("delete", "cloned", true)
				mu.Lock()
				defer mu.Unlock()
				if len(mutations) != 0 {
					t.Fatal("modified unsafe target")
				}
				return
			}
			run("start", "cloned", true)
			run("configure", "configured", false)
			if scenario == "missing capacity" {
				run("resize", "configured", true)
				return
			}
			if scenario == "wrong task" {
				run("resize", "quarantined", true)
				return
			}
			run("resize", "prepared", false)
			run("resize", "prepared", true)
			if scenario == "expired start" {
				run("start", "prepared", true)
				db, e := scheduler.OpenStore(t.Context(), filepath.Join(dir, "pilot.db"))
				if e != nil {
					t.Fatal(e)
				}
				_, e = db.Exec("UPDATE vm_operations SET started_at=started_at-31000 WHERE action='pilot-start'")
				if e != nil {
					t.Fatal(e)
				}
				db.Close()
				run("status", "quarantined", true)
				mu.Lock()
				defer mu.Unlock()
				if mutations[base+"/status/start"] != 1 || mutations[base] != 0 {
					t.Fatal("retried or deleted on timeout", mutations)
				}
				return
			}
			if scenario == "resume start" {
				run("start", "prepared", true)
				run("start", "prepared", true)
				testStartupTask(t, dir, plan, string(ca), srv.URL, id)
				run("status", "running", false)
			} else {
				run("start", "running", false)
			}
			if scenario == "automatic ACL" {
				testGuestAccess(t, dir, plan, string(ca), srv.URL, &acl)
			}
			var binding host.GuestBinding
			if scenario == "normal" {
				client, err := proxmox.New(srv.URL, token, "pilot-secret", ca)
				if err != nil {
					t.Fatal(err)
				}
				mu.Lock()
				pinned := proxmox.Machine{UUID: uuid, Volume: vol, Digest: digest}
				mu.Unlock()
				mac, err := client.GuestMAC(t.Context(), plan, pinned)
				if err != nil || mac != "52:54:00:ab:cd:02" {
					t.Fatal(mac, err)
				}
				mu.Lock()
				sourceMAC = mac
				mu.Unlock()
				if _, err = client.GuestMAC(t.Context(), plan, pinned); err != provider.ErrConflict {
					t.Fatal("accepted cloned MAC", err)
				}
				binding = testIdentification(t, dir, cfg, plan, srv, id, certificate, func(mode string) {
					mu.Lock()
					defer mu.Unlock()
					qgaMode = mode
					reads = 0
				})
				checkBinding(t, dir, binding, true)
			}
			run("delete", "running", true)
			if scenario == "failed shutdown" {
				run("stop", "running", true)
				run("force-stop", "stopped", false)
			} else {
				run("stop", "stopped", false)
			}
			if scenario == "normal" {
				checkBinding(t, dir, binding, false)
			}
			switch scenario {
			case "disk remains", "lost visibility":
				run("delete", "stopped", true)
				run("status", "stopped", true)
				run("delete", "stopped", true)
			case "failed delete", "missing delete response":
				run("delete", "quarantined", true)
			default:
				run("delete", "deleted", false)
				run("delete", "deleted", true)
			}
			mu.Lock()
			defer mu.Unlock()
			if mutations[base] != 1 {
				t.Fatal("expected exactly one delete")
			}
		})
	}
}

func seedPilot(t *testing.T, dir string, plan proxmox.Preview, uuid, volume, digest string) {
	t.Helper()
	db, err := scheduler.OpenStore(t.Context(), filepath.Join(dir, "pilot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	j := pool.Clones{DB: db, Now: time.Now}
	payload, _ := json.Marshal(plan)
	job := pool.Clone{Connection: provider.Connection{ID: plan.Endpoint, ClusterScope: plan.Pilot.ClusterScope}, PoolID: "lab", PoolRevision: 1, Deadline: time.Now().Add(time.Minute),
		Request: provider.CreateRequest{RequestID: plan.Approval(), Identity: provider.Identity{InstanceID: "vm1", OwnerID: "test", Generation: 1},
			Spec: provider.Spec{Target: provider.InstanceRef{ExternalID: "301", Node: "n1"}, Storage: "local", ResourcePool: "lab", TemplateRevision: plan.Template.Digest}}}
	if err = j.ClaimPilot(t.Context(), job, payload); err != nil {
		t.Fatal(err)
	}
	if err = j.SavePilotTask(t.Context(), plan.Approval(), provider.OperationRef{Node: "n1", ID: "clone"}); err != nil {
		t.Fatal(err)
	}
	clone, err := j.Pilot(t.Context(), "vm1")
	if err != nil {
		t.Fatal(err)
	}
	clone.Volume, clone.Digest = volume, digest
	if err = j.FinishPilot(t.Context(), clone, "cloned", uuid); err != nil {
		t.Fatal(err)
	}
}

func testStartupTask(t *testing.T, dir string, plan proxmox.Preview, ca, endpoint string, id bootstrap.Identity) {
	t.Helper()
	ctx := t.Context()
	db, err := scheduler.OpenStore(ctx, filepath.Join(dir, "pilot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	registry, err := host.OpenRegistry(ctx, filepath.Join(dir, "hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	if err := os.MkdirAll(filepath.Join(dir, "provider-secrets"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "provider-secrets", "token"), []byte("pilot-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	p := vmProvider{SecretRef: "token", CA: ca, vmDetails: vmDetails{Scope: "a", Version: "9.1.1", TokenID: plan.TokenID, Endpoint: endpoint, Node: "n1", VMID: 301, TemplateID: 900, Storage: "local", ResourcePool: "lab", Bridge: "vmbr1"}}
	item := pool.Config{VMID: 301, InstanceID: "vm1", Approval: plan.Approval(), Connection: provider.Connection{ClusterScope: "a"}, Resources: provider.Resources{CPUs: 4, MemoryMiB: 8192, DiskGiB: 32}}
	j := &pool.Clones{DB: db, Now: time.Now}
	w := realPool{name: "lab", item: item, p: p, m: &managedServer{registry: registry, data: dir}, a: &managedRuntime{clones: j}}
	if entries, ok := w.inspect(ctx, false); ok || entries[0].Reason != "Recheck task status" {
		t.Fatal(entries)
	}
	job, err := j.Pilot(ctx, "vm1")
	if err != nil || job.State != "running" {
		t.Fatal(job.State, err)
	}
	binding, err := registry.BindGuest(ctx, "vm1", 1, job.RequestID, id, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.InvalidateGuests(ctx); err != nil {
		t.Fatal(err)
	}
	if active, err := registry.GuestActive(ctx, binding); err != nil || active {
		t.Fatal(active, err)
	}
	if entries, ok := w.inspect(ctx, true); !ok || !entries[0].Bound {
		t.Fatal(entries)
	}
	if job, err := j.Pilot(ctx, "vm1"); err != nil || job.Consumed {
		t.Fatal("restore review consumed guest", err)
	}
	if entries, ok := w.inspect(ctx, false); !ok {
		t.Fatal(entries)
	}
	if job, err := j.Pilot(ctx, "vm1"); err != nil || !job.Consumed {
		t.Fatal("lost transport not retired", err)
	}
}
