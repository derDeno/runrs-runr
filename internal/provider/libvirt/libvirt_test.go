package libvirt

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/simulation"
)

type fakeVirsh struct {
	machine Config
	live    string
	offline bool
	writes  int
}

func (f *fakeVirsh) run(ctx context.Context, args ...string) (string, error) {
	if f.offline {
		return "", provider.ErrTemporary
	}
	switch args[0] {
	case "hostname":
		return f.machine.Node, nil
	case "domcapabilities":
		return `<domainCapabilities><vcpu max="8"/><cpu><mode name="host-passthrough" supported="yes"/></cpu></domainCapabilities>`, nil
	case "net-list":
		return f.machine.Resources.Network, nil
	case "list":
		if f.live != "" {
			return f.machine.UUID, nil
		}
		return "", nil
	case "create":
		f.writes++
		raw, err := os.ReadFile(args[1])
		f.live = string(raw)
		return "", err
	case "dumpxml":
		return f.live, nil
	case "domstate":
		return "running", nil
	case "shutdown":
		f.writes++
		f.live = ""
		return "", nil
	}
	return "", provider.ErrInvalid
}

func fixture(t *testing.T) (*Client, *fakeVirsh, provider.CreateRequest) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "lv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	dir = resolved
	raw := make([]byte, 512)
	m := Config{Node: "kvm", Pool: "pilot", Directory: dir, Template: filepath.Join(dir, "template"), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), UUID: "abcabcab-1234-4567-89ab-0123456789ab", Resources: provider.Resources{CPUs: 2, MemoryMiB: 2048, DiskGiB: 1, Network: "isolated"}}
	if err = os.WriteFile(m.Template, raw, 0600); err != nil {
		t.Fatal(err)
	}
	c, err := New(m)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeVirsh{machine: m}
	c.run = f.run
	return c, f, provider.CreateRequest{RequestID: "request", Identity: provider.Identity{InstanceID: "id", OwnerID: "controller", Generation: 1}, Spec: c.Spec()}
}

func TestProviderContract(t *testing.T) {
	for _, kind := range []string{"simulation", "libvirt"} {
		t.Run(kind, func(t *testing.T) {
			c, _, req := fixture(t)
			var p provider.Provider = c
			if kind == "simulation" {
				p = simulation.New(simulation.Config{Node: req.Spec.Target.Node, Storage: req.Spec.Storage, ResourcePool: req.Spec.ResourcePool}, time.Now)
			}
			ctx := t.Context()
			if _, err := p.Probe(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := p.Validate(ctx, req.Spec); err != nil {
				t.Fatal(err)
			}
			if _, err := p.Create(ctx, req); err != nil {
				t.Fatal(err)
			}
			if _, err := p.Create(ctx, req); !errors.Is(err, provider.ErrConflict) {
				t.Fatal("collision", err)
			}
			get := func() provider.InstanceRequest {
				v, err := p.Inspect(ctx, req.Spec.Target)
				if err != nil || v.Identity != req.Identity || !v.CloneComplete || v.UUID == "" {
					t.Fatal(v, err)
				}
				return provider.InstanceRequest{RequestID: "op", Instance: v}
			}
			if _, err := p.Configure(ctx, provider.ChangeRequest{InstanceRequest: get(), Resources: c.cfg.Resources}); err != nil {
				t.Fatal(err)
			}
			start := get()
			if _, err := p.Start(ctx, start); err != nil {
				t.Fatal(err)
			}
			running := get()
			if !running.Instance.Running || running.Instance.Resources != c.cfg.Resources {
				t.Fatal(running)
			}
			if _, err := p.Delete(ctx, running); !errors.Is(err, provider.ErrConflict) {
				t.Fatal("deleted live VM")
			}
			if _, err := p.Stop(ctx, running); err != nil {
				t.Fatal(err)
			}
			remove := get()
			stale := remove
			stale.Instance.UUID = "other"
			if _, err := p.Delete(ctx, stale); !errors.Is(err, provider.ErrConflict) {
				t.Fatal("accepted wrong UUID")
			}
			if _, err := p.Delete(ctx, remove); err != nil {
				t.Fatal(err)
			}
			inv, err := p.Inventory(ctx, provider.Filter{})
			if err != nil || !inv.Complete || len(inv.Instances) != 0 {
				t.Fatal(inv, err)
			}
		})
	}
}

func TestNoMutationOnProviderFailureOrReplacement(t *testing.T) {
	c, f, req := fixture(t)
	ctx := t.Context()
	if _, err := c.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	v, err := c.Inspect(ctx, req.Spec.Target)
	if err != nil {
		t.Fatal(err)
	}
	r := provider.InstanceRequest{RequestID: "op", Instance: v}
	f.offline = true
	if _, err := c.Delete(ctx, r); !errors.Is(err, provider.ErrTemporary) {
		t.Fatal(err)
	}
	f.offline = false
	f.live = strings.Replace(c.domain(v), marker(v), "foreign", 1)
	if _, err := c.Delete(ctx, r); !errors.Is(err, provider.ErrConflict) {
		t.Fatal(err)
	}
	f.live = ""
	if err := os.Remove(c.path(".raw")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.path(".raw"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(c.path(".raw"), 1<<30); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Delete(ctx, r); !errors.Is(err, provider.ErrConflict) {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.path(".raw")); err != nil || f.writes != 0 {
		t.Fatal("touched replacement")
	}
}

func TestVirtioIdentity(t *testing.T) {
	c, _, req := fixture(t)
	ctx := t.Context()
	if _, err := c.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	v, err := c.Inspect(ctx, req.Spec.Target)
	if err != nil {
		t.Fatal(err)
	}
	r := provider.InstanceRequest{RequestID: "op", Instance: v}
	if _, err := c.Start(ctx, r); err != nil {
		t.Fatal(err)
	}
	r.Instance.Running = true
	l, err := net.Listen("unix", c.path(".sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, id := range []string{v.UUID, "abcabcab-1234-4567-89ab-0123456789aa"} {
		raw, _ := json.Marshal(bootstrap.Identity{UUID: id, Key: make([]byte, 32)})
		go func() {
			conn, err := l.Accept()
			if err == nil {
				defer conn.Close()
				fmt.Fprintln(conn, string(raw))
			}
		}()
		got, err := c.Identity(ctx, r)
		if id == v.UUID && (err != nil || got.UUID != id) || id != v.UUID && !errors.Is(err, bootstrap.ErrIdentity) {
			t.Fatal(got, err)
		}
	}
}

func TestDomainSchema(t *testing.T) {
	if _, err := exec.LookPath("virt-xml-validate"); err != nil {
		t.Skip("libvirt domain schemas not installed")
	}
	c, _, req := fixture(t)
	c.cfg.Resources.Sockets = 2
	c.cfg.Resources.CPUModel = "host"
	xml := c.domain(provider.Observation{UUID: c.cfg.UUID, Resources: c.cfg.Resources, Identity: req.Identity})
	path := filepath.Join(t.TempDir(), "domain.xml")
	if err := os.WriteFile(path, []byte(xml), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "virt-xml-validate", path, "domain").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

func TestHiddenRunningDomainDoesNotFreeSlot(t *testing.T) {
	c, f, req := fixture(t)
	ctx := t.Context()
	if _, err := c.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	v, err := c.Inspect(ctx, req.Spec.Target)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", c.path(".sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := c.Delete(ctx, provider.InstanceRequest{RequestID: "delete", Instance: v}); !errors.Is(err, provider.ErrUnknown) {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.path(".raw")); err != nil || f.writes != 0 {
		t.Fatal("hidden domain lost disk")
	}
}

func TestMismatchedTemplateNeverBoots(t *testing.T) {
	c, f, req := fixture(t)
	if err := os.WriteFile(c.cfg.Template, make([]byte, 1024), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Create(t.Context(), req); !errors.Is(err, provider.ErrConflict) {
		t.Fatal(err)
	}
	inv, err := c.Inventory(t.Context(), provider.Filter{})
	if err == nil || inv.Complete || f.writes != 0 {
		t.Fatal("unverified clone treated as ready")
	}
}

func TestInventoryAndHardware(t *testing.T) {
	c, f, req := fixture(t)
	root := c.cfg.Directory
	for _, d := range []string{"templates", "pools"} {
		if e := os.Mkdir(filepath.Join(root, d), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Link(c.cfg.Template, filepath.Join(root, "templates", "linux.raw")); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(c.cfg.Template, filepath.Join(root, "templates", "other.raw")); e != nil {
		t.Fatal(e)
	}
	cat, e := discover(t.Context(), root, f.run)
	if e != nil || len(cat.Targets) != 1 || cat.Targets[0].Template != "linux" || cat.Targets[0].MaxCPU != 8 || cat.Targets[0].Bridge != "isolated" {
		t.Fatal(cat, e)
	}
	c.cfg.Resources.CPUModel = "host"
	c.cfg.Resources.Sockets = 2
	if checkCPU("<domainCapabilities/>", c.cfg.Resources) == nil {
		t.Fatal("missing host passthrough")
	}
	if _, err := c.Create(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	v, err := c.Inspect(t.Context(), req.Spec.Target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start(t.Context(), provider.InstanceRequest{RequestID: "start", Instance: v}); err != nil {
		t.Fatal(err)
	}
	v.Running = true
	identity := provider.InstanceRequest{RequestID: "mac", Instance: v}
	if _, err := c.GuestMAC(t.Context(), identity); err == nil {
		t.Fatal("missing MAC")
	}
	f.live = strings.Replace(f.live, `<interface type="network">`, `<interface type="network"><mac address="52:54:00:ab:cd:01"/>`, 1)
	if mac, err := c.GuestMAC(t.Context(), identity); err != nil || mac != "52:54:00:ab:cd:01" {
		t.Fatal(mac, err)
	}
	if !strings.Contains(f.live, `<cpu mode="host-passthrough"><topology sockets="2" cores="1" threads="1"/>`) {
		t.Fatal(f.live)
	}
	f.live = strings.Replace(f.live, `sockets="2"`, `sockets="1"`, 1)
	if _, err := c.Inspect(t.Context(), req.Spec.Target); err == nil {
		t.Fatal("accepted topology drift")
	}
	c.cfg.Resources.DiskGiB = 65536
	if !errors.Is(CheckSpace(c.cfg, 10000), provider.ErrCapacity) {
		t.Fatal("accepted impossible batch")
	}
	c.cfg.Resources.RequireFirewall = true
	if _, e := New(c.cfg); e == nil {
		t.Fatal("accepted Proxmox flag")
	}
}
