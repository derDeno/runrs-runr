package provider

// Catalog is a bounded, advisory snapshot. It never grants permission to clone.
type Catalog struct {
	Version  string
	NextVMID int
	Pools    []string
	Targets  []Placement
}
type Placement struct {
	Node, Template, Storage, Bridge string
	TemplateID, VLAN, MaxCPU        int
	Firewall                        bool
	DiskGiB, FreeGiB, MemoryMiB     int64
}

func (c *Catalog) Add(p Placement) error {
	if len(c.Targets) >= 512 {
		return ErrCapacity
	}
	c.Targets = append(c.Targets, p)
	return nil
}
