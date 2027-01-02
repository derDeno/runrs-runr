package proxmox

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
)

// Target is a single proposed full clone on the template node, on a local bridge.
type Target struct {
	Node, Storage, Bridge, Pool string
	TemplateID, VMID            int
	VLAN                        int
	DiskGiB                     int64
	Sockets                     int    `json:",omitempty"`
	CPUModel                    string `json:",omitempty"`
	ReserveGiB                  int    `json:",omitempty"`
	RequireFirewall             bool   `json:",omitempty"`
	Cores                       int    `json:",omitempty"`
	MemoryMiB                   int    `json:",omitempty"`
}

var segment = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,95}$`)

func (t Target) valid() bool {
	for _, s := range []string{t.Node, t.Storage, t.Bridge, t.Pool} {
		if !segment.MatchString(s) {
			return false
		}
	}
	resources := provider.Resources{CPUs: t.Cores, Sockets: t.Sockets, CPUModel: t.CPUModel,
		ReserveGiB: t.ReserveGiB, RequireFirewall: t.RequireFirewall}
	return resources.ValidHardware("proxmox") && t.Cores >= 0 && t.MemoryMiB >= 0 && t.TemplateID >= 100 && t.TemplateID <= 999999999 && t.VMID >= 100 && t.VMID <= 999999999 &&
		t.TemplateID != t.VMID && t.VLAN >= 0 && t.VLAN <= 4094 && t.DiskGiB > 0 && t.DiskGiB < (1<<33)-int64(t.ReserveGiB)
}

type Permission struct {
	Operation string
	Privilege string
	Paths     []string
	Granted   bool
}

type Report struct {
	template          Hardware
	At                time.Time
	Version           string
	Target            Target
	Inventory         Inventory
	Permissions       []Permission
	Issues            []string
	TargetIDAvailable bool
}

// Check is diagnostic only. Even a successful check cannot reserve a VMID,
// guarantee complete inventory or authorize a later write.
func (c *Client) Check(ctx context.Context, t Target) (Report, error) { return c.check(ctx, t, false) }
func (c *Client) check(ctx context.Context, t Target, replacing bool) (Report, error) {
	r := Report{At: time.Now().UTC(), Target: t}
	if !t.valid() {
		return Report{}, provider.ErrInvalid
	}
	var version struct{ Version string }
	if err := c.get(ctx, "/version", nil, &version); err != nil {
		return r, fmt.Errorf("version: %w", err)
	}
	if !segment.MatchString(version.Version) {
		return r, ErrResponse
	}
	r.Version = version.Version
	if err := c.permissions(ctx, &r); err != nil {
		return r, fmt.Errorf("permissions: %w", err)
	}
	if err := c.inventory(ctx, &r, replacing); err != nil {
		return r, err
	}
	for _, p := range r.Permissions {
		if !p.Granted {
			return r, provider.ErrPermission
		}
	}
	if len(r.Issues) > 0 {
		if s := r.Inventory.Storage; s != nil && s.Active && s.Enabled && s.Avail < (t.DiskGiB+int64(t.ReserveGiB))<<30 {
			return r, provider.ErrCapacity
		}
		return r, provider.ErrConflict
	}
	return r, nil
}

func (c *Client) permissions(ctx context.Context, r *Report) error {
	t := r.Target
	source := "/vms/" + strconv.Itoa(t.TemplateID)
	dest := "/vms/" + strconv.Itoa(t.VMID)
	pool := "/pool/" + t.Pool
	storage := "/storage/" + t.Storage
	network := "/sdn/zones/localnetwork/" + t.Bridge
	if t.VLAN != 0 {
		network += "/" + strconv.Itoa(t.VLAN)
	}
	node := "/nodes/" + t.Node
	rights := map[string]map[string]Flag{}
	for _, path := range []string{node, source, dest, pool, storage, network} {
		var result map[string]map[string]Flag
		if err := c.get(ctx, "/access/permissions", url.Values{"path": {path}}, &result); err != nil {
			return err
		}
		rights[path] = result[path]
	}
	// The value is the propagation flag. Presence, including a zero value,
	// grants the privilege on this exact path.
	require := func(operation, priv string, paths ...string) {
		check := Permission{Operation: operation, Privilege: priv, Paths: paths}
		for _, path := range paths {
			if _, ok := rights[path][priv]; ok {
				check.Granted = true
			}
		}
		r.Permissions = append(r.Permissions, check)
	}
	require("inventory", "Sys.Audit", node)
	require("inventory", "Pool.Audit", pool)
	require("inventory", "VM.Audit", source)
	require("clone", "VM.Clone", source)
	require("clone", "VM.Allocate", dest, pool)
	require("clone", "Datastore.AllocateSpace", storage)
	if _, ok := rights[storage]["Datastore.Allocate"]; ok {
		require("verify-volume", "Datastore.Allocate", storage)
	} else {
		require("verify-volume", "Datastore.Audit", storage)
	}
	require("network", "SDN.Use", network)
	require("inspect", "VM.Audit", dest, pool)
	for _, key := range []string{"CPU", "Memory", "Disk", "Network", "Options"} {
		require("configure", "VM.Config."+key, dest, pool)
	}
	require("power", "VM.PowerMgmt", dest, pool)
	require("delete", "VM.Allocate", dest, pool)
	if !templateRights(rights[source]) {
		r.Issues = append(r.Issues, "template privileges exceed VM.Audit and VM.Clone")
	}
	return nil
}

func templateRights(rights map[string]Flag) bool {
	for priv := range rights {
		if strings.HasPrefix(priv, "VM.") && priv != "VM.Clone" && priv != "VM.Audit" {
			return false
		}
	}
	return true
}
