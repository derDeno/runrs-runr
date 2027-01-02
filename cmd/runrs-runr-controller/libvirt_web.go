package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/libvirt"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

const localScope = "libvirt-local"

var errLocalCheck = errors.New("Check the KVM host, network, storage and RAW template checksum.")

type localVM interface {
	provider.Provider
	Spec() provider.Spec
	VerifyTemplate(context.Context) error
	Identity(context.Context, provider.InstanceRequest) (bootstrap.Identity, error)
	GuestMAC(context.Context, provider.InstanceRequest) (string, error)
}

func (m *managedServer) localClient(cfg libvirt.Config) (localVM, error) {
	if m.kvmOpen != nil {
		return m.kvmOpen(cfg)
	}
	return libvirt.New(cfg)
}

func localRoot() string {
	root := os.Getenv("RUNRS_LIBVIRT_ROOT")
	if !filepath.IsAbs(root) || root == "/" || filepath.Clean(root) != root {
		return ""
	}
	for _, dir := range []string{root, filepath.Join(root, "templates"), filepath.Join(root, "pools")} {
		real, err := filepath.EvalSymlinks(dir)
		info, e := os.Stat(dir)
		if err != nil || real != dir || e != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
			return ""
		}
	}
	return root
}

func localUUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (m *managedServer) saveLocal(r *http.Request, next *managedConfig, name string) error {
	old := next.Providers[name]

	if old.Name != "" && (old.Kind != "libvirt" || old.Locked) {
		return errVMConflict
	}
	for id, h := range next.Pools {
		item := h[len(h)-1]
		if item.Uses(name) && (item.Kind != "libvirt" || item.Enabled || item.Draining || m.livePool(r.Context(), id)) {
			return errVMBusy
		}
	}
	p := vmProvider{LocalRoot: localRoot(), vmDetails: vmDetails{Manifest: old.Manifest, Kind: "libvirt", Name: name, Scope: localScope, Node: value(r, "node"), Endpoint: "qemu:///system", Arch: "amd64", Bridge: value(r, "bridge"), Storage: value(r, "template"), Digest: strings.ToLower(value(r, "sha256")), DiskGiB: numberField(r, "disk_limit"), AgentVersion: value(r, "agent_version"), RunnerVersion: value(r, "runner_version"), Revision: old.Revision + 1}}
	p.Remote = value(r, "remote")
	if p.Remote != "" {
		target, ok := kvmRemotes()[p.Remote]
		if !ok || target.Node != p.Node {
			return errVMInvalid
		}
		p.Endpoint, p.Scope, p.LocalRoot, p.RemotePin = "SSH / "+p.Remote, target.scope, target.Root, target.pin
	}
	if old.Name != "" && (old.Remote != p.Remote || old.RemotePin != p.RemotePin) {
		return errVMConflict
	}
	for _, other := range next.Providers {
		if other.Scope == p.Scope && other.Kind != "libvirt" {
			return errVMConflict
		}
	}
	if p.Manifest != nil && !p.Manifest.valid(p.DiskGiB) {
		return errManifest
	}
	if p.LocalRoot == "" || !setupName.MatchString(p.Storage) || !vmSegment.MatchString(p.AgentVersion) || !vmSegment.MatchString(p.RunnerVersion) || !vmSegment.MatchString(p.Node) {
		return errVMInvalid
	}
	if _, err := p.localMachine("probe", localUUID(), provider.Resources{Network: p.Bridge, CPUs: 1, MemoryMiB: 512, DiskGiB: p.DiskGiB}); err != nil {
		return errVMInvalid
	}
	if next.Providers == nil {
		next.Providers = map[string]vmProvider{}
	}
	next.Providers[name] = p
	return nil
}

// Only the operator's root and validated single-component names determine paths.
func (p vmProvider) localMachine(name, id string, r provider.Resources) (libvirt.Config, error) {
	if p.Kind != "libvirt" || !p.validKVM() || !setupName.MatchString(p.Storage) || !setupName.MatchString(name) {
		return libvirt.Config{}, errLocalCheck
	}
	cfg := libvirt.Config{Node: p.Node, Pool: name, Directory: filepath.Join(p.LocalRoot, "pools", name), Template: filepath.Join(p.LocalRoot, "templates", p.Storage+".raw"), SHA256: p.Digest, UUID: id, Resources: r}
	_, err := libvirt.New(cfg)
	return cfg, err
}

func (m *managedServer) checkLocal(ctx context.Context, p vmProvider, name string, r provider.Resources) (int64, error) {
	poolCheck := name != ""
	if name == "" {
		name = "probe"
	}
	cfg, err := p.localMachine(name, localUUID(), r)
	if err != nil {
		return 0, errLocalCheck
	}
	var size int64
	var group []scaleMember
	if poolCheck {
		if a := m.active.Load(); a != nil && a.clones != nil {
			group, err = members(ctx, a.clones, name)
			current, _ := m.config.Pools.Current(name)
			for _, t := range current.Targets() {
				if t.Connection.ClusterScope == p.Scope {
					group = targetMembers(group, t.Connection.ID)
					break
				}
			}
			if err != nil {
				return 0, errLocalCheck
			}
		}
	}
	err = m.externalVMCall(func() error {
		if poolCheck {
			if e := p.storageCall(ctx, cfg, "files", group); e != nil {
				return e
			}
		}
		if p.Remote != "" {
			v, e := newRemoteVM(p.Remote, p.RemotePin, cfg)
			if e != nil {
				return e
			}
			reply, e := v.call(ctx, helperRequest{Action: "preview"})
			size = reply.Size
			return e
		}
		var e error
		size, e = m.previewMachine(ctx, cfg)
		return e
	})
	if err != nil || size < 1 || size > int64(r.DiskGiB) {
		return 0, errLocalCheck
	}
	return size, nil
}

func (m *managedServer) previewMachine(ctx context.Context, cfg libvirt.Config) (int64, error) {
	// Preview never creates the pool directory.
	if _, e := os.Lstat(cfg.Directory); errors.Is(e, os.ErrNotExist) {
		cfg.Directory = filepath.Dir(cfg.Directory)
	}
	c, e := m.localClient(cfg)
	if e != nil {
		return 0, e
	}
	if _, e = c.Validate(ctx, c.Spec()); e != nil {
		return 0, e
	}
	if e = c.VerifyTemplate(ctx); e != nil {
		return 0, e
	}
	info, e := os.Lstat(cfg.Template)
	if e != nil {
		return 0, e
	}
	return (info.Size() + (1 << 30) - 1) >> 30, nil
}

func localApproval(p vmProvider, item pool.Config) string {
	item.Alternatives = nil
	item.Approval = ""
	item.Enabled = false
	item.Draining = false
	raw, _ := json.Marshal(struct {
		Root, Runner, Agent string
		Pool                pool.Config
		Pin                 string `json:",omitempty"`
	}{p.LocalRoot, p.RunnerVersion, p.AgentVersion, item, p.RemotePin})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (w realPool) localPlan(id string) (kvmPlan, error) {
	c, p := w.item, w.p
	if !p.matches(c) || c.Kind != "libvirt" || c.ResourcePool != w.name || localApproval(p, c) != c.Approval {
		return kvmPlan{}, errVMConflict
	}
	cfg, err := p.localMachine(w.name, id, c.Resources)
	if err != nil {
		return kvmPlan{}, err
	}
	n := scheduler.GuestConfig{PoolLimit: c.MaxInstances, InstallationID: c.Installation, Profile: "vm-" + w.name, Budget: scheduler.Profile{CPUs: 1, Parallel: 1, MemoryBytes: 256 << 20, MinFreeBytes: 1 << 30}, Manifest: host.GuestManifest{OS: "linux", Arch: "amd64", RunnerVersion: p.RunnerVersion, AgentVersion: p.AgentVersion, RunnerDir: "/opt/runrs-runr/runner"}}
	if p.Manifest != nil {
		n.Manifest.Trust = p.Manifest.Trust
		n.Budget.MemoryBytes = uint64(max(256, p.Manifest.FreeRAMMiB)) << 20
		n.Budget.MinFreeBytes = uint64(p.Manifest.FreeMiB) << 20
	}
	return kvmPlan{Machine: cfg, Native: n, RunnerGroupID: c.RunnerGroupID, PoolApproval: c.Approval}, n.Validate()
}

func checkPoolFiles(dir string, group []scaleMember) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) && len(group) == 0 {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
		return provider.ErrConflict
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, v := range group {
		for _, ext := range []string{".raw", ".pin", ".json", ".sock"} {
			known["rr-"+v.external+ext] = true
		}
	}
	for _, file := range files {
		if !known[file.Name()] || file.Type()&os.ModeSymlink != 0 {
			return provider.ErrConflict
		}
	}
	return nil
}
