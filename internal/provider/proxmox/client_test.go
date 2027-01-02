package proxmox

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/derDeno/runrs-runr/internal/provider"
)

const id = "ci@pve!runner"
const secret = "do-not-print-token"

var pilot = Target{Node: "n1", Bridge: "vmbr1", VLAN: 100, Pool: "rr", Storage: "local", TemplateID: 900, VMID: 301, DiskGiB: 32}

func server(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "PVEAPIToken="+id+"="+secret || !strings.HasPrefix(r.URL.Path, "/api2/json/") {
			t.Error("unexpected request or authentication")
			w.WriteHeader(400)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	client, err := New(srv.URL, id, secret, ca)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client, srv
}

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"ok", nil}, {"no firewall", provider.ErrConflict}, {"reserve", provider.ErrCapacity}, {"missing model", provider.ErrConflict}, {"direct", nil}, {"no clone", provider.ErrPermission}, {"no pool allocation", provider.ErrPermission},
		{"no network", provider.ErrPermission}, {"no disk", provider.ErrPermission}, {"template control", provider.ErrConflict},
		{"no template", provider.ErrConflict}, {"wrong id", provider.ErrConflict}, {"occupied", provider.ErrConflict},
		{"offline", provider.ErrConflict}, {"space", provider.ErrCapacity}, {"vlan", provider.ErrConflict}, {"second disk", provider.ErrConflict},
		{"locked", provider.ErrConflict}, {"bridge", provider.ErrConflict}, {"too large", provider.ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			acl := map[string]map[string]int{
				"/nodes/n1":                         {"Sys.Audit": 0},
				"/vms/900":                          {"VM.Audit": 1, "VM.Clone": 0},
				"/vms/301":                          {},
				"/pool/rr":                          {"VM.Allocate": 1, "VM.Audit": 1, "Pool.Audit": 1, "VM.Config.CPU": 1, "VM.Config.Memory": 1, "VM.Config.Options": 1, "VM.Config.Disk": 1, "VM.Config.Network": 1, "VM.PowerMgmt": 1},
				"/storage/local":                    {"Datastore.AllocateSpace": 1, "Datastore.Audit": 1},
				"/sdn/zones/localnetwork/vmbr1/100": {"SDN.Use": 0},
			}
			switch tc.name {
			case "direct":
				delete(acl["/pool/rr"], "VM.Allocate")
				acl["/vms/301"]["VM.Allocate"] = 0
			case "no pool allocation":
				delete(acl["/pool/rr"], "VM.Allocate")
			case "no clone":
				delete(acl["/vms/900"], "VM.Clone")
			case "no network":
				delete(acl["/sdn/zones/localnetwork/vmbr1/100"], "SDN.Use")
			case "no disk":
				delete(acl["/pool/rr"], "VM.Config.Disk")
			case "template control":
				acl["/vms/900"]["VM.PowerMgmt"] = 0
			}
			c, _ := server(t, func(w http.ResponseWriter, r *http.Request) {
				var data any
				switch r.URL.Path {
				case "/api2/json/version":
					data = map[string]string{"version": "9.1.1"}
				case "/api2/json/access/permissions":
					p := r.URL.Query().Get("path")
					if _, ok := acl[p]; !ok || len(r.URL.Query()) != 1 {
						t.Errorf("unexpected permission path %s", p)
					}
					data = map[string]any{p: acl[p]}
				case "/api2/json/nodes":
					status := "online"
					if tc.name == "offline" {
						status = "offline"
					}
					data = []any{map[string]string{"node": "n1", "status": status}}
				case "/api2/json/pools":
					data = []any{map[string]string{"poolid": "rr"}}
				case "/api2/json/cluster/resources":
					if r.URL.Query().Get("type") != "vm" {
						t.Error("expected VM filter")
					}
					guests := []any{map[string]any{"vmid": 900, "node": "n1", "type": "qemu", "template": 1, "status": "stopped"}}
					if tc.name == "no template" {
						guests = []any{}
					}
					if tc.name == "occupied" {
						guests = append(guests, map[string]any{"vmid": 301, "type": "lxc", "node": "n2"})
					}
					data = guests
				case "/api2/json/cluster/nextid":
					if r.URL.Query().Get("vmid") != "301" || tc.name == "occupied" {
						t.Error("unexpected nextid request")
					}
					data = "301"
					if tc.name == "wrong id" {
						data = 302
					}
				case "/api2/json/nodes/n1/capabilities/qemu/cpu":
					data = []any{map[string]string{"name": "kvm64"}}
				case "/api2/json/nodes/n1/storage":
					size := int64(100 << 30)
					if tc.name == "space" {
						size = 1
					}
					data = []any{map[string]any{"storage": "local", "content": "iso,images", "active": true, "enabled": 1, "avail": size}}
				case "/api2/json/nodes/n1/network":
					vlans := "2 50-200"
					if tc.name == "vlan" {
						vlans = "2-99"
					}
					data = []any{map[string]any{"iface": "vmbr1", "type": "bridge", "active": 1, "bridge_vlan_aware": 1, "bridge_vids": vlans}}
				case "/api2/json/nodes/n1/qemu/900/config":
					if tc.name == "no template" || tc.name == "offline" {
						t.Error("inspected unavailable template")
					}
					cfg := map[string]any{"template": 1, "scsi0": "local:base-900-disk-0,size=16G", "net0": "virtio=foo,bridge=vmbr1,tag=100", "description": secret}
					switch tc.name {
					case "locked":
						cfg["lock"] = "clone"
					case "bridge":
						cfg["net0"] = "bridge=other"
					case "second disk":
						cfg["scsi1"] = "local:data,size=1G"
					case "too large":
						cfg["scsi0"] = "local:large,size=1T"
					}
					data = cfg
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				json.NewEncoder(w).Encode(map[string]any{"data": data})
			})
			target := pilot
			switch tc.name {
			case "no firewall":
				target.RequireFirewall = true
			case "reserve":
				target.ReserveGiB = 100
			case "missing model":
				target.CPUModel = "host"
			}
			report, err := c.Check(t.Context(), target)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v: %+v", err, tc.want, report)
			}
			raw, _ := json.Marshal(report)
			if strings.Contains(string(raw), secret) || report.Inventory.Complete {
				t.Fatal("unsafe inventory")
			}
			if err == nil && (report.Version != "9.1.1" || !report.TargetIDAvailable || report.Inventory.TemplateDiskBytes != 16<<30 || len(report.Permissions) != 16) {
				t.Fatalf("bad report %+v", report)
			}
			if tc.want == provider.ErrPermission && !slices.ContainsFunc(report.Permissions, func(p Permission) bool { return !p.Granted }) {
				t.Fatal("missing permission not reported")
			}
		})
	}
}

func TestEndpointAndTLS(t *testing.T) {
	for _, endpoint := range []string{"http://example.org", "https://user@host", "https://host/foo", "https://host?key=value", "https://host/#x"} {
		if _, err := New(endpoint, id, secret, nil); !errors.Is(err, provider.ErrInvalid) {
			t.Fatal(endpoint)
		}
	}
	if _, err := New("https://host", id, secret, []byte("bad")); !errors.Is(err, ErrTLS) {
		t.Fatal(err)
	}
	c, srv := server(t, func(http.ResponseWriter, *http.Request) { t.Error("credentials sent despite invalid TLS or target") })
	untrusted, err := New(srv.URL, id, secret, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer untrusted.Close()
	if _, err := untrusted.Check(t.Context(), pilot); !errors.Is(err, ErrTLS) {
		t.Fatal(err)
	}
	c.http.Transport.(*http.Transport).TLSClientConfig.ServerName = "other.invalid"
	if _, err := c.Check(t.Context(), pilot); !errors.Is(err, ErrTLS) {
		t.Fatal(err)
	}
	bad := pilot
	bad.Node = "../version"
	if _, err := c.Check(t.Context(), bad); !errors.Is(err, provider.ErrInvalid) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Check(ctx, pilot); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestFailedRequests(t *testing.T) {
	for status, want := range map[int]error{200: ErrResponse, 302: ErrRedirect, 401: provider.ErrPermission, 403: provider.ErrPermission, 429: provider.ErrTemporary, 503: provider.ErrTemporary} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			c, _ := server(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", "/api2/json/other")
				w.WriteHeader(status)
				fmt.Fprintf(w, `{"data":null,"errors":{"secret":%q}}`, secret)
			})
			_, err := c.Check(t.Context(), pilot)
			if !errors.Is(err, want) || strings.Contains(err.Error(), secret) || calls.Load() != 1 {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

func TestCatalogCandidate(t *testing.T) {
	raw := map[string]json.RawMessage{
		"template": json.RawMessage("1"), "digest": json.RawMessage(`"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`),
		"scsi0": json.RawMessage(`"local:base,size=1536M"`), "net0": json.RawMessage(`"virtio=x,bridge=ci,firewall=1,tag=42"`)}
	nets := []Network{{Iface: "ci", Type: "bridge", Active: true, VLANAware: true, VLANs: "40-50"}}
	got, ok := candidate(raw, nets)
	if !ok || got.DiskGiB != 2 || got.VLAN != 42 || !got.Firewall {
		t.Fatal(got)
	}
	nets[0].VLANs = "2-41"
	if _, ok := candidate(raw, nets); ok {
		t.Fatal("incompatible VLAN")
	}
	nets[0].VLANs = ""
	raw["net0"] = json.RawMessage(`"virtio=x,bridge=ci,firewall=0,firewall=1"`)
	if _, ok := candidate(raw, nets); ok {
		t.Fatal("ambiguous firewall flag")
	}
}

func TestNICMAC(t *testing.T) {
	raw := map[string]json.RawMessage{"net0": json.RawMessage(`"virtio=52:54:00:AB:CD:01,bridge=vmbr0"`)}
	if got := nicMAC(raw); got != "52:54:00:ab:cd:01" {
		t.Fatal(got)
	}
	raw["net1"] = raw["net0"]
	if nicMAC(raw) != "" {
		t.Fatal("ambiguous MAC")
	}
}
