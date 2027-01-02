// Package provider defines the controller's VM adapter boundary.
package provider

import (
	"context"
	"errors"
	"time"
)

var (
	ErrPermission = errors.New("provider permission denied")
	ErrInvalid    = errors.New("invalid provider configuration")
	ErrCapacity   = errors.New("insufficient provider capacity")
	ErrConflict   = errors.New("provider identity conflict")
	ErrTemporary  = errors.New("provider temporarily unavailable")
	ErrUnknown    = errors.New("provider outcome unknown")
)

type Connection struct{ ID, ClusterScope string }
type Capabilities struct {
	Architectures, CloneModes, Networks, IdentityMethods []string
	DiskGrowth                                           bool
}
type Filter struct {
	Node  string
	Limit int
}
type Inventory struct {
	Instances []Observation
	At        time.Time
	Complete  bool
}
type InstanceRef struct{ ExternalID, Node string }
type Identity struct {
	OwnerID, InstanceID string
	Generation          int64
}
type Spec struct {
	Target                                  InstanceRef
	TemplateRevision, ResourcePool, Storage string
}
type Plan struct {
	Spec                             Spec
	RequiredBytes                    int64
	Restrictions, MissingPermissions []string
}
type CreateRequest struct {
	RequestID string
	Identity  Identity
	Spec      Spec
}
type InstanceRequest struct {
	RequestID string
	Instance  Observation
}
type ChangeRequest struct {
	InstanceRequest
	Resources
}
type Resources struct {
	CPUs, MemoryMiB, DiskGiB int
	Network                  string
	Sockets                  int    `json:",omitempty"`
	CPUModel                 string `json:",omitempty"`
	ReserveGiB               int    `json:",omitempty"`
	RequireFirewall          bool   `json:",omitempty"`
}

// CPUs always counts virtual processors across all sockets.
func (r Resources) ValidHardware(kind string) bool {
	return (r.Sockets == 0 || (r.Sockets == 1 || r.Sockets == 2 || r.Sockets == 4) && r.CPUs > 0 && r.CPUs%r.Sockets == 0) &&
		(r.CPUModel == "" || r.CPUModel == "host") && r.ReserveGiB >= 0 && r.ReserveGiB <= 65536 && (!r.RequireFirewall || kind == "proxmox")
}

type Observation struct {
	Resources                            Resources
	Ref                                  InstanceRef
	Identity                             Identity
	UUID, ResourcePool, TemplateRevision string
	Template, Running, CloneComplete     bool
}
type OperationRef struct{ Node, ID string }

// A nil task denotes synchronous completion on success.
type Operation struct{ Task *OperationRef }
type TaskStatus struct{ Done, Success bool }

type Provider interface {
	Probe(context.Context) (Capabilities, error)
	Inventory(context.Context, Filter) (Inventory, error)
	Validate(context.Context, Spec) (Plan, error)
	Create(context.Context, CreateRequest) (Operation, error)
	Configure(context.Context, ChangeRequest) (Operation, error)
	Start(context.Context, InstanceRequest) (Operation, error)
	Stop(context.Context, InstanceRequest) (Operation, error)
	Delete(context.Context, InstanceRequest) (Operation, error)
	Inspect(context.Context, InstanceRef) (Observation, error)
	Task(context.Context, OperationRef) (TaskStatus, error)
}

// Registry binds verified connections at startup. Never redirect a persisted
// operation to another cluster when a connection is replaced.
type Registry map[Connection]Provider

func (r Registry) Lookup(c Connection) (Provider, error) {
	if c.ID == "" || c.ClusterScope == "" || r[c] == nil {
		return nil, ErrInvalid
	}
	return r[c], nil
}
