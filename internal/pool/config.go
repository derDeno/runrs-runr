package pool

import (
	"errors"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
)

// Catalog retains each pool's immutable snapshots in setup.db. Revision numbers
// are one-based positions. Disabling a pool appends a snapshot like any edit.
type Catalog map[string][]Config

type Config struct {
	Alternatives                             []Placement        `json:",omitempty"`
	Lifecycle                                provider.Lifecycle `json:",omitzero"`
	GuestTrust                               string             `json:",omitempty"`
	RepositoryKey                            string             `json:",omitempty"`
	ManifestKey                              string             `json:",omitempty"`
	TemplateTest                             bool               `json:",omitempty"`
	Version                                  int
	Kind                                     string
	Connection                               provider.Connection
	Node, Storage, ResourcePool              string
	TemplateRevision                         string
	Resources                                provider.Resources
	Installation, RunnerGroupID              int64
	Label                                    string
	MinReady, MaxInstances, MaxCreating      int
	CloneSeconds                             int
	Priority, IdleSeconds                    int
	Budget                                   Budget
	Enabled                                  bool
	Automatic                                bool
	VMIDEnd                                  int
	Draining                                 bool
	ProviderRevision, VLAN, VMID, TemplateID int
	InstanceID, Approval                     string
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,95}$`)

func (c Catalog) Revision(id string, revision int64) (Config, bool) {
	versions := c[id]
	if revision < 1 || revision > int64(len(versions)) {
		return Config{}, false
	}
	return versions[revision-1], true
}

func (c Catalog) Current(id string) (Config, bool) {
	return c.Revision(id, int64(len(c[id])))
}

func (c Catalog) Validate() error { return c.validate(false) }
func (c Catalog) validate(singleTarget bool) error {
	connections := map[string]provider.Connection{}
	scopes := map[string]Config{}
	type route struct {
		installation int64
		label        string
	}
	routes := map[route]bool{}
	for name, versions := range c {
		if !identifier.MatchString(name) || len(versions) == 0 {
			return errors.New("invalid VM pool name or empty revision history")
		}
		for _, cfg := range versions {
			real := cfg.ManagedVM()
			if len(cfg.Alternatives) > 0 {
				if !real || !cfg.Automatic || cfg.TemplateTest || len(cfg.Alternatives) > 7 {
					return errors.New("invalid VM placement group")
				}
				targets := cfg.Targets()
				for i, t := range targets[1:] {
					if err := (Catalog{name: {t}}).validate(true); err != nil {
						return err
					}
					for _, prev := range targets[:i+1] {
						if prev.Connection.ID == t.Connection.ID || prev.Overlaps(t) || prev.Connection.ClusterScope == t.Connection.ClusterScope && (t.Kind == "libvirt" || prev.Node == t.Node && prev.Storage == t.Storage) {
							return errors.New("duplicate VM placement")
						}
					}
					if old, ok := connections[t.Connection.ID]; ok && old != t.Connection {
						return errors.New("VM provider cannot change cluster scope")
					}
					connections[t.Connection.ID] = t.Connection
				}
			}
			validLimits := cfg.ValidLimits()
			if singleTarget {
				validLimits = cfg.ValidTargetLimits()
			}
			if cfg.Lifecycle != (provider.Lifecycle{}) && (!real || !validLimits) {
				return errors.New("invalid VM lifecycle")
			}
			if real && !cfg.Resources.ValidHardware(cfg.Kind) {
				return errors.New("invalid VM hardware")
			}
			if cfg.Budget != (Budget{}) {
				if real || !cfg.Budget.valid() || cfg.IdleSeconds < 1 || cfg.IdleSeconds > 86400*30 || cfg.Priority < 0 || cfg.Priority > 100 || cfg.MaxInstances > 10000 || cfg.MaxCreating > 64 || !cfg.Budget.fits(Budget{}, cfg.Resources) {
					return errors.New("invalid VM scaling budget, priority or idle timeout")
				}
			}
			if cfg.Kind == "libvirt" && (!validLimits || cfg.ProviderRevision < 1 || cfg.Priority < 0 || cfg.Priority > 100 || cfg.Installation < 1 || cfg.RunnerGroupID < 1 || cfg.Enabled && cfg.Draining || !strings.HasPrefix(cfg.Label, "rr-vm-") || len(cfg.TemplateRevision) != 64 || len(cfg.Approval) != 64 || cfg.CloneSeconds > 3600 || cfg.Resources.CPUs > 256 || cfg.Resources.MemoryMiB < 512 || cfg.Resources.MemoryMiB > 1048576 || cfg.Resources.DiskGiB > 65536 || cfg.VMID != 0 || cfg.VMIDEnd != 0 || cfg.TemplateID != 0 || cfg.VLAN != 0 || cfg.ResourcePool != name) {
				return errors.New("invalid libvirt pool configuration")
			}
			if cfg.Kind == "proxmox" && (cfg.Priority < 0 || cfg.Priority > 100 || cfg.ProviderRevision < 1 || cfg.VMID < 100 || cfg.TemplateID < 100 ||
				cfg.VMID == cfg.TemplateID || cfg.VLAN < 0 || cfg.VLAN > 4094 || !validLimits || cfg.CloneSeconds > 3600 || cfg.Resources.CPUs > 256 ||
				cfg.Resources.MemoryMiB < 512 || cfg.Resources.MemoryMiB > 1048576 || cfg.Resources.DiskGiB > 65536 ||
				!identifier.MatchString(cfg.InstanceID) || len(cfg.Approval) != 64 || len(cfg.TemplateRevision) != 40 ||
				!strings.HasPrefix(cfg.Label, "rr-") || cfg.Installation < 1 || cfg.Enabled &&
				cfg.Draining) {
				return errors.New("invalid VM pool configuration")
			}
			if !real && (cfg.Resources.CPUs > 65536 || cfg.Resources.MemoryMiB > 1<<30 || cfg.Resources.DiskGiB > 1<<30) {
				return errors.New("invalid VM resources")
			}
			if cfg.Version != 1 || (!real && (cfg.Kind != "simulation" || cfg.Automatic)) {
				return errors.New("unsupported VM pool version or provider")
			}
			for _, field := range []string{cfg.Connection.ID, cfg.Connection.ClusterScope, cfg.Node, cfg.Storage, cfg.ResourcePool, cfg.TemplateRevision, cfg.Resources.Network, cfg.Label} {
				if !identifier.MatchString(field) {
					return errors.New("invalid VM pool identifier")
				}
			}
			if cfg.Resources.CPUs < 1 || cfg.Resources.MemoryMiB < 1 || cfg.Resources.DiskGiB < 1 ||
				cfg.MinReady < 0 || cfg.MinReady > cfg.MaxInstances || cfg.MaxCreating < 1 || cfg.MaxCreating > cfg.MaxInstances ||
				cfg.CloneSeconds < 1 || int64(cfg.CloneSeconds) > math.MaxInt64/int64(time.Second) {
				return errors.New("invalid VM pool resources, limits or clone timeout")
			}
			if cfg.Installation < 0 || cfg.RunnerGroupID < 0 || (cfg.Installation == 0) != (cfg.RunnerGroupID == 0) || (cfg.Enabled && cfg.Installation == 0) {
				return errors.New("invalid VM pool installation or runner group")
			}
			conn := cfg.Connection
			if old, ok := connections[conn.ID]; ok && old != conn {
				return errors.New("VM provider cannot change cluster scope")
			}
			connections[conn.ID] = conn
			if real {
				continue
			}
			// A simulated cluster has one fixed placement, shared across connections.
			if old, ok := scopes[conn.ClusterScope]; ok && (old.Node != cfg.Node || old.Storage != cfg.Storage || old.ResourcePool != cfg.ResourcePool) {
				return errors.New("inconsistent simulated cluster placement")
			}
			scopes[conn.ClusterScope] = cfg
		}
		latest := versions[len(versions)-1]
		if latest.Enabled {
			key := route{latest.Installation, strings.ToLower(latest.Label)}
			if routes[key] {
				return errors.New("duplicate VM pool routing label")
			}
			routes[key] = true
		}
	}
	return nil
}

func (cfg Config) ManagedVM() bool { return cfg.Kind == "proxmox" || cfg.Kind == "libvirt" }

func (cfg Config) ValidLimits() bool {
	if !cfg.ValidTargetLimits() {
		return false
	}
	if cfg.Kind != "proxmox" || !cfg.Automatic {
		return true
	}
	capacity := 0
	for _, t := range cfg.Targets() {
		if !t.ValidTargetLimits() {
			return false
		}
		capacity += t.VMIDEnd - t.VMID + 1
	}
	return cfg.MaxInstances <= capacity
}

// ValidTargetLimits checks a single destination. The pool-wide limit
// may exceed this destination's VMID range when several are approved.
func (cfg Config) ValidTargetLimits() bool {
	if !cfg.Lifecycle.Valid() || (!cfg.Automatic || cfg.TemplateTest) && cfg.Lifecycle != (provider.Lifecycle{}) {
		return false
	}
	if cfg.TemplateTest && (!cfg.Automatic || len(cfg.ManifestKey) != 64 || cfg.MaxInstances != 1 || cfg.MaxCreating != 1 || cfg.MinReady != 0) {
		return false
	}
	if cfg.Kind == "libvirt" {
		return cfg.Automatic && cfg.MaxInstances >= 1 && cfg.MaxInstances <= 16 && cfg.MaxCreating >= 1 && cfg.MaxCreating <= cfg.MaxInstances && cfg.MinReady >= 0 && cfg.MinReady <= cfg.MaxInstances && cfg.IdleSeconds >= 30 && cfg.IdleSeconds <= 86400
	}
	if !cfg.Automatic {
		return cfg.MaxInstances == 1 && cfg.MaxCreating == 1 && cfg.MinReady == 0
	}
	return cfg.MaxInstances >= 1 && cfg.VMID >= 100 && cfg.VMIDEnd <= 999999999 && cfg.VMIDEnd >= cfg.VMID && cfg.VMIDEnd-cfg.VMID < 16 && cfg.MaxInstances <= 16 &&
		(cfg.TemplateID < cfg.VMID || cfg.TemplateID > cfg.LastVMID()) && cfg.MaxCreating >= 1 && cfg.MaxCreating <= cfg.MaxInstances &&
		cfg.MinReady >= 0 && cfg.MinReady <= cfg.MaxInstances && cfg.IdleSeconds >= 30 && cfg.IdleSeconds <= 86400
}

func (cfg Config) LastVMID() int {
	if cfg.Automatic {
		return cfg.VMIDEnd
	}
	return cfg.VMID
}

func (cfg Config) matches(connection provider.Connection, node, template, resourcePool string) bool {
	return cfg.Connection == connection && cfg.TemplateRevision == template &&
		cfg.Node == node && cfg.ResourcePool == resourcePool
}
