// Package simulation implements a synchronous in-memory VM cluster.
package simulation

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
)

type Config struct{ Node, Storage, ResourcePool string }

type Cluster struct {
	mu               sync.Mutex
	config           Config
	now              func() time.Time
	instances        map[string]provider.Observation
	creates, deletes int
	before, after    error
	incomplete       bool
}

var _ provider.Provider = (*Cluster)(nil)

func New(config Config, now func() time.Time) *Cluster {
	return &Cluster{config: config, now: now, instances: make(map[string]provider.Observation)}
}

// FailNext injects a fault before a write or after committing its side effects.
func (c *Cluster) FailNext(before, after error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.before, c.after = before, after
}

func (c *Cluster) SetIncomplete(v bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.incomplete = v
}

// Put simulates an out-of-band change, including reuse of a VMID.
func (c *Cluster) Put(vm provider.Observation) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.instances[vm.Ref.ExternalID] = vm
}

func (c *Cluster) Calls() (creates, deletes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.creates, c.deletes
}

func (c *Cluster) Probe(ctx context.Context) (provider.Capabilities, error) {
	return provider.Capabilities{Architectures: []string{"amd64"}, CloneModes: []string{"full"}}, ctx.Err()
}

func (c *Cluster) Inventory(ctx context.Context, f provider.Filter) (provider.Inventory, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	inv := provider.Inventory{At: c.now(), Complete: !c.incomplete}
	for _, vm := range c.instances {
		if f.Node == "" || vm.Ref.Node == f.Node {
			inv.Instances = append(inv.Instances, vm)
		}
	}
	sort.Slice(inv.Instances, func(i, j int) bool { return inv.Instances[i].Ref.ExternalID < inv.Instances[j].Ref.ExternalID })
	if f.Limit > 0 && len(inv.Instances) > f.Limit {
		inv.Instances = inv.Instances[:f.Limit]
		inv.Complete = false
	}
	return inv, ctx.Err()
}

func (c *Cluster) Validate(ctx context.Context, s provider.Spec) (provider.Plan, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return provider.Plan{Spec: s}, c.validate(ctx, s)
}

func (c *Cluster) validate(ctx context.Context, s provider.Spec) error {
	if s.Target.ExternalID == "" || s.TemplateRevision == "" || s.Target.Node == "" || s.ResourcePool == "" || s.Storage == "" ||
		s.Target.Node != c.config.Node || s.Storage != c.config.Storage || s.ResourcePool != c.config.ResourcePool {
		return provider.ErrInvalid
	}
	if _, exists := c.instances[s.Target.ExternalID]; exists {
		return provider.ErrConflict
	}
	return ctx.Err()
}

func (c *Cluster) Create(ctx context.Context, r provider.CreateRequest) (provider.Operation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.creates++
	if err := c.validate(ctx, r.Spec); err != nil {
		return provider.Operation{}, err
	}
	if r.RequestID == "" || r.Identity.OwnerID == "" || r.Identity.InstanceID == "" || r.Identity.Generation <= 0 {
		return provider.Operation{}, provider.ErrInvalid
	}
	return c.write(func() {
		c.instances[r.Spec.Target.ExternalID] = provider.Observation{Ref: r.Spec.Target, Identity: r.Identity, UUID: "sim-" + r.RequestID, ResourcePool: r.Spec.ResourcePool, TemplateRevision: r.Spec.TemplateRevision, CloneComplete: true}
	})
}

func (c *Cluster) write(apply func()) (provider.Operation, error) {
	before, after := c.before, c.after
	c.before, c.after = nil, nil
	if before != nil {
		return provider.Operation{}, before
	}
	apply()
	return provider.Operation{}, after
}

func (c *Cluster) Inspect(ctx context.Context, ref provider.InstanceRef) (provider.Observation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	vm, ok := c.instances[ref.ExternalID]
	if !ok || vm.Ref != ref {
		return provider.Observation{}, provider.ErrUnknown
	}
	return vm, ctx.Err()
}

func (c *Cluster) change(ctx context.Context, r provider.InstanceRequest, action string, resources *provider.Resources) (provider.Operation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if action == "delete" {
		c.deletes++
	}
	if err := ctx.Err(); err != nil {
		return provider.Operation{}, err
	}
	vm, ok := c.instances[r.Instance.Ref.ExternalID]
	if !ok || vm != r.Instance || vm.Template || vm.UUID == "" || !vm.CloneComplete ||
		vm.ResourcePool != c.config.ResourcePool || vm.Ref.Node != c.config.Node ||
		vm.Identity.OwnerID == "" || vm.Identity.InstanceID == "" || vm.Identity.Generation <= 0 ||
		r.RequestID == "" || ((action == "delete" || action == "configure") && vm.Running) {
		return provider.Operation{}, provider.ErrConflict
	}
	return c.write(func() {
		if action == "delete" {
			delete(c.instances, vm.Ref.ExternalID)
			return
		}
		if resources != nil {
			vm.Resources = *resources
		}
		vm.Running = action == "start"
		c.instances[vm.Ref.ExternalID] = vm
	})
}

func (c *Cluster) Start(ctx context.Context, r provider.InstanceRequest) (provider.Operation, error) {
	return c.change(ctx, r, "start", nil)
}
func (c *Cluster) Stop(ctx context.Context, r provider.InstanceRequest) (provider.Operation, error) {
	return c.change(ctx, r, "stop", nil)
}
func (c *Cluster) Delete(ctx context.Context, r provider.InstanceRequest) (provider.Operation, error) {
	return c.change(ctx, r, "delete", nil)
}
func (c *Cluster) Configure(ctx context.Context, r provider.ChangeRequest) (provider.Operation, error) {
	if r.CPUs <= 0 || r.MemoryMiB <= 0 || r.DiskGiB <= 0 || r.DiskGiB < r.Instance.Resources.DiskGiB || r.Network == "" {
		return provider.Operation{}, provider.ErrInvalid
	}
	return c.change(ctx, r.InstanceRequest, "configure", &r.Resources)
}
func (c *Cluster) Task(context.Context, provider.OperationRef) (provider.TaskStatus, error) {
	return provider.TaskStatus{}, provider.ErrUnknown
}
