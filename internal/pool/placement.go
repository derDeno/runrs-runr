package pool

import (
	"reflect"

	"github.com/derDeno/runrs-runr/internal/provider"
)

func (c Config) Equal(other Config) bool { return reflect.DeepEqual(c, other) }

// Placement contains only the target-specific part of an approved preview.
// Routing, guest permissions, lifecycle and resource limits belong to the pool.
type Placement struct {
	Connection                                                           provider.Connection
	Node, Storage, ResourcePool, TemplateRevision, ManifestKey, Approval string
	ProviderRevision, TemplateID, VMID, VMIDEnd                          int
}

func (c Config) Placement() Placement {
	return Placement{Connection: c.Connection, Node: c.Node, Storage: c.Storage, ResourcePool: c.ResourcePool, TemplateRevision: c.TemplateRevision, ManifestKey: c.ManifestKey, Approval: c.Approval, ProviderRevision: c.ProviderRevision, TemplateID: c.TemplateID, VMID: c.VMID, VMIDEnd: c.VMIDEnd}
}

func (c Config) Targets() []Config {
	extra := c.Alternatives
	c.Alternatives = nil
	out := []Config{c}
	for _, p := range extra {
		t := c
		t.Connection, t.Node, t.Storage, t.ResourcePool = p.Connection, p.Node, p.Storage, p.ResourcePool
		t.TemplateRevision, t.ManifestKey, t.Approval = p.TemplateRevision, p.ManifestKey, p.Approval
		t.ProviderRevision, t.TemplateID, t.VMID, t.VMIDEnd = p.ProviderRevision, p.TemplateID, p.VMID, p.VMIDEnd
		out = append(out, t)
	}
	return out
}

func (c Config) Target(id string) (Config, bool) {
	for _, t := range c.Targets() {
		if t.Connection.ID == id || id == "" && len(c.Alternatives) == 0 {
			return t, true
		}
	}
	return Config{}, false
}

func (c Config) Uses(id string) bool { _, ok := c.Target(id); return id != "" && ok }

func (c Config) Overlaps(other Config) bool {
	if c.Kind != "proxmox" || other.Kind != "proxmox" {
		return false
	}
	for _, a := range c.Targets() {
		for _, b := range other.Targets() {
			if a.Connection.ClusterScope == b.Connection.ClusterScope && a.VMID <= b.LastVMID() && b.VMID <= a.LastVMID() {
				return true
			}
		}
	}
	return false
}
