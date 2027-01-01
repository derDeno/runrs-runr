package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
)

func TestPilotFullClone(t *testing.T) {
	for _, scenario := range []string{"resume", "running", "failed", "lost", "wrong source", "foreign", "wrong pool", "wrong uuid", "wrong storage", "changed", "restore", "version", "range", "wrong approval", "onboot", "wrong upid", "changed after submit", "redirect"} {
		t.Run(scenario, func(t *testing.T) {
			const token = "test@pve!pilot"
			const secret = "private-test-credential"
			const upid = "UPID:n1:00000010:012345678:62123456:qmclone:900:test@pve!pilot:"
			const uuid = "aaaa1111-2222-3333-4444-555555555555"
			dir := t.TempDir()
			var posts, polls, reads atomic.Int32
			var name, description atomic.Value
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "PVEAPIToken="+token+"="+secret {
					t.Error("wrong credentials")
				}
				path := strings.TrimPrefix(r.URL.Path, "/api2/json")
				if r.Method != "GET" && (r.Method != "POST" || path != "/nodes/n1/qemu/900/clone") {
					t.Error("unexpected mutation")
					w.WriteHeader(400)
					return
				}
				var data any
				switch path {
				case "/version":
					data = map[string]string{"version": "9.1.1"}
				case "/nodes":
					data = []any{map[string]string{"node": "n1", "status": "online"}}
				case "/pools":
					data = []any{map[string]string{"poolid": "lab"}}
				case "/access/permissions":
					p := r.URL.Query().Get("path")
					rights := map[string]int{"Sys.Audit": 1, "Pool.Audit": 1, "VM.Audit": 1, "VM.Allocate": 1, "VM.Config.CPU": 1, "VM.Config.Network": 1, "VM.Config.Memory": 1, "VM.Config.Disk": 1, "VM.Config.Options": 1, "VM.PowerMgmt": 1, "SDN.Use": 1, "Datastore.AllocateSpace": 1, "Datastore.Audit": 1}
					if p == "/vms/900" {
						rights = map[string]int{"VM.Clone": 1, "VM.Audit": 1}
					}
					data = map[string]any{p: rights}
				case "/cluster/resources":
					guests := []any{map[string]any{"vmid": 900, "node": "n1", "type": "qemu", "template": 1, "status": "stopped"}}
					if posts.Load() > 0 {
						poolName := "lab"
						if scenario == "wrong pool" {
							poolName = "other"
						}
						guests = append(guests, map[string]any{"vmid": 301, "type": "qemu", "node": "n1", "pool": poolName, "status": "stopped"})
					}
					data = guests
				case "/cluster/nextid":
					data = 301
				case "/nodes/n1/storage":
					data = []any{map[string]any{"storage": "local", "content": "images", "active": 1, "enabled": 1, "avail": 64 << 30}}
				case "/nodes/n1/network":
					data = []any{map[string]any{"iface": "vmbr1", "active": 1, "type": "bridge"}}
				case "/nodes/n1/qemu/900/config":
					digest := strings.Repeat("a", 40)
					if reads.Add(1) > 1 && scenario == "changed" || posts.Load() > 0 && scenario == "changed after submit" {
						digest = strings.Repeat("b", 40)
					}
					data = map[string]any{"template": 1, "digest": digest, "scsi0": "local:base-900-disk-0,size=16G", "net0": "virtio=foo,bridge=vmbr1", "cores": 2, "memory": "4096", "onboot": scenario == "onboot", "description": secret}
				case "/nodes/n1/qemu/900/clone":
					if posts.Add(1) != 1 || r.Method != "POST" || r.ParseForm() != nil || r.URL.RawQuery != "" {
						t.Error("invalid submission")
					}
					f := r.PostForm
					if len(f) != 6 || f.Get("newid") != "301" || f.Get("storage") != "local" || f.Get("pool") != "lab" || f.Get("full") != "1" || !strings.HasPrefix(f.Get("name"), "rr-301-") || !strings.Contains(f.Get("description"), "owner=test instance=job1 generation=1") {
						t.Errorf("unexpected form %v", f)
					}
					name.Store(f.Get("name"))
					description.Store(f.Get("description"))
					if scenario == "redirect" {
						http.Redirect(w, r, "/api2/json/other", http.StatusTemporaryRedirect)
						return
					}
					db, err := sql.Open("sqlite", filepath.Join(dir, "pilot.db"))
					if err != nil {
						t.Error(err)
						return
					}
					defer db.Close()
					var intent int
					if err := db.QueryRow("SELECT count(*) FROM vm_operations WHERE instance_id='job1' AND task_id IS NULL AND clone_plan IS NOT NULL").Scan(&intent); err != nil || intent != 1 {
						t.Error("intent missing before POST")
					}
					if scenario == "lost" {
						http.Error(w, secret, 502)
						return
					}
					data = upid
					if scenario == "wrong source" {
						data = strings.Replace(upid, ":900:", ":301:", 1)
					}
				case "/nodes/n1/tasks/" + upid + "/status":
					count := polls.Add(1)
					if scenario == "resume" && count == 1 {
						http.Error(w, secret, 403)
						return
					}
					status := map[string]string{"node": "n1", "upid": upid, "status": "stopped", "exitstatus": "OK"}
					if scenario == "wrong upid" {
						status["upid"] = "other"
					}
					if scenario == "running" && count == 1 {
						status["status"] = "running"
						delete(status, "exitstatus")
					}
					if scenario == "failed" {
						status["exitstatus"] = secret
					}
					data = status
				case "/nodes/n1/qemu/301/config":
					if polls.Load() == 0 || scenario == "failed" {
						t.Error("queried target before successful task")
					}
					cfg := map[string]any{"digest": strings.Repeat("b", 40), "scsi0": "local:vm-301-disk-0,size=16G", "net0": "virtio=bar,bridge=vmbr1", "cores": 2, "memory": "4096", "smbios1": "uuid=" + uuid, "description": description.Load(), "name": name.Load()}
					switch scenario {
					case "foreign":
						cfg["description"] = "different"
					case "wrong uuid":
						cfg["smbios1"] = "uuid=bad"
					case "wrong storage":
						cfg["scsi0"] = "other:vm-301-disk-0,size=16G"
					}
					data = cfg
				default:
					t.Errorf("unexpected path %s", path)
				}
				json.NewEncoder(w).Encode(map[string]any{"data": data})
			}))
			defer server.Close()
			cfg := pveConfig{Endpoint: server.URL, TokenID: token, TokenFile: "token", CAFile: "ca",
				Target: proxmox.Target{Node: "n1", Bridge: "vmbr1", Storage: "local", Pool: "lab", TemplateID: 900, VMID: 301, DiskGiB: 32},
				Pilot:  proxmox.Pilot{Owner: "test", InstanceID: "job1", TestedVersion: "9.1.1", ClusterScope: "a", FirstVMID: 300, LastVMID: 399}}
			if scenario == "version" {
				cfg.Pilot.TestedVersion = "8.0"
			}
			if scenario == "range" {
				cfg.Pilot.FirstVMID = 302
			}
			body, _ := json.Marshal(cfg)
			for file, content := range map[string][]byte{"config": body, "token": []byte(secret), "ca": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})} {
				if err := os.WriteFile(filepath.Join(dir, file), content, 0600); err != nil {
					t.Fatal(err)
				}
			}
			run := func(mode, approval string, result any) error {
				t.Helper()
				var output bytes.Buffer
				err := runProxmox(t.Context(), mode, filepath.Join(dir, "config"), dir, approval, &output)
				if strings.Contains(output.String(), secret) || err != nil && strings.Contains(err.Error(), secret) {
					t.Fatal("secret in output")
				}
				if output.Len() > 0 && json.Unmarshal(output.Bytes(), result) != nil {
					t.Fatal("bad output")
				}
				return err
			}
			var preview struct {
				Plan     proxmox.Preview
				Approval string
			}
			err := run("preview", "", &preview)
			if posts.Load() != 0 {
				t.Fatal("preview wrote")
			}
			if scenario == "version" || scenario == "range" || scenario == "onboot" {
				if err == nil {
					t.Fatal("unsafe preview")
				}
				return
			}
			if err != nil || preview.Plan.Template.DiskBytes != 16<<30 || !preview.Plan.ResizePending || preview.Approval != preview.Plan.Approval() {
				t.Fatalf("invalid preview %v", err)
			}
			if scenario == "restore" {
				store, err := control.Open(t.Context(), filepath.Join(dir, "control.db"))
				if err != nil {
					t.Fatal(err)
				}
				err = store.Change(t.Context(), control.Audit{Actor: "test", Action: "restore"}, func(s *control.Settings) error { s.ProviderRestoreLock = true; return nil })
				store.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "wrong approval" {
				preview.Approval = "wrong"
			}
			var job pool.PilotClone
			err = run("clone", preview.Approval, &job)
			if scenario == "changed" || scenario == "restore" || scenario == "wrong approval" {
				if err == nil || posts.Load() != 0 {
					t.Fatal("unapproved clone")
				}
				return
			}
			if scenario == "resume" {
				if !errors.Is(err, provider.ErrPermission) || job.Task.ID != upid || job.State != "unknown" {
					t.Fatalf("missing resumable task: %v %+v", err, job)
				}
				err = run("status", "", &job)
			}
			if scenario == "resume" || scenario == "running" {
				if err != nil || job.State != "cloned" || job.Volume != "local:vm-301-disk-0" || job.Digest != strings.Repeat("b", 40) || job.UUID != uuid || job.Task.ID != upid || polls.Load() != 2 {
					t.Fatalf("clone not verified: %v %+v", err, job)
				}
			} else if err == nil || job.State != "quarantined" || job.UUID != "" {
				t.Fatalf("expected quarantine: %v %+v", err, job)
			}
			if err := run("clone", preview.Approval, &job); err == nil || posts.Load() != 1 {
				t.Fatal("repeated clone")
			}
		})
	}
}
