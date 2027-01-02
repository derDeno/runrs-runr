package proxmox

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/derDeno/runrs-runr/internal/provider"
)

// Discover only proposes visible same-node clones. The VMID and all rights
// are checked again by Preview against the operator's final selection.
func (c *Client) Discover(ctx context.Context) (provider.Catalog, error) {
	var result provider.Catalog
	var version struct{ Version string }
	var pools []struct{ PoolID string }
	var nodes []Node
	var guests []Guest
	var next json.Number
	for _, req := range []struct {
		path   string
		params url.Values
		dest   any
	}{
		{"/version", nil, &version}, {"/pools", nil, &pools}, {"/nodes", nil, &nodes},
		{"/cluster/resources", url.Values{"type": {"vm"}}, &guests}, {"/cluster/nextid", nil, &next},
	} {
		if err := c.get(ctx, req.path, req.params, req.dest); err != nil {
			return provider.Catalog{}, err
		}
	}
	result.Version = version.Version
	result.NextVMID, _ = strconv.Atoi(next.String())
	if !segment.MatchString(result.Version) || result.NextVMID < 100 || result.NextVMID > 999999999 {
		return provider.Catalog{}, ErrResponse
	}
	cache := map[string]map[string]Flag{}
	allowed := func(path, priv string) bool {
		if _, seen := cache[path]; !seen {
			var rights map[string]map[string]Flag
			if c.get(ctx, "/access/permissions", url.Values{"path": {path}}, &rights) != nil {
				return false
			}
			cache[path] = rights[path]
		}
		_, ok := cache[path][priv]
		return ok
	}
	for _, pool := range pools {
		if segment.MatchString(pool.PoolID) && allowed("/pool/"+pool.PoolID, "Pool.Audit") {
			result.Pools = append(result.Pools, pool.PoolID)
		}
	}
	slices.Sort(result.Pools)
	for _, node := range nodes {
		base := "/nodes/" + node.Node
		if node.Status != "online" || !segment.MatchString(node.Node) || !allowed(base, "Sys.Audit") {
			continue
		}
		var stores []Storage
		var nets []Network
		if c.get(ctx, base+"/storage", nil, &stores) != nil || c.get(ctx, base+"/network", nil, &nets) != nil {
			continue
		}
		for _, g := range guests {
			if err := ctx.Err(); err != nil {
				return provider.Catalog{}, err
			}
			if g.Type != "qemu" || !g.Template || g.Status != "stopped" || g.Node != node.Node || g.VMID < 100 || g.VMID > 999999999 {
				continue
			}
			id := strconv.Itoa(g.VMID)
			if !allowed("/vms/"+id, "VM.Audit") || !allowed("/vms/"+id, "VM.Clone") || !templateRights(cache["/vms/"+id]) {
				continue
			}
			var raw map[string]json.RawMessage
			if c.get(ctx, base+"/qemu/"+id+"/config", nil, &raw) != nil {
				continue
			}
			placement, ok := candidate(raw, nets)
			if !ok {
				continue
			}
			network := "/sdn/zones/localnetwork/" + placement.Bridge
			if placement.VLAN != 0 {
				network += "/" + strconv.Itoa(placement.VLAN)
			}
			if !allowed(network, "SDN.Use") {
				continue
			}
			placement.Node, placement.TemplateID, placement.MaxCPU, placement.MemoryMiB = node.Node, g.VMID, node.MaxCPU, node.MaxMem>>20
			for _, s := range stores {
				if !bool(s.Active) || !bool(s.Enabled) || !segment.MatchString(s.Storage) || !slices.Contains(strings.Split(s.Content, ","), "images") || s.Avail>>30 < placement.DiskGiB {
					continue
				}
				path := "/storage/" + s.Storage
				if !allowed(path, "Datastore.AllocateSpace") || !(allowed(path, "Datastore.Audit") || allowed(path, "Datastore.Allocate")) {
					continue
				}
				placement.Storage, placement.FreeGiB = s.Storage, s.Avail>>30
				if err := result.Add(placement); err != nil {
					return provider.Catalog{}, err
				}
			}
		}
	}
	if ctx.Err() != nil {
		return provider.Catalog{}, ctx.Err()
	}
	return result, nil
}

func candidate(raw map[string]json.RawMessage, nets []Network) (provider.Placement, bool) {
	var p provider.Placement
	for key, v := range raw {
		if !nicKey.MatchString(key) {
			continue
		}
		var spec string
		if json.Unmarshal(v, &spec) != nil {
			return p, false
		}
		for _, pair := range strings.Split(spec, ",") {
			k, val, _ := strings.Cut(pair, "=")
			switch k {
			case "bridge":
				p.Bridge = val
			case "tag":
				p.VLAN, _ = strconv.Atoi(val)
			case "firewall":
				p.Firewall = val == "1"
			}
		}
	}
	if !segment.MatchString(p.Bridge) || p.VLAN < 0 || p.VLAN > 4094 || !slices.ContainsFunc(nets, func(n Network) bool {
		return n.Iface == p.Bridge && n.Type == "bridge" && bool(n.Active) && n.permits(p.VLAN)
	}) {
		return p, false
	}
	r := Report{Target: Target{Bridge: p.Bridge, VLAN: p.VLAN, DiskGiB: 65536}}
	checkTemplate(&r, raw)
	if len(r.Issues) > 0 || !r.template.supported() {
		return p, false
	}
	if json.Unmarshal(raw["name"], &p.Template) != nil || !segment.MatchString(p.Template) {
		p.Template = ""
	}
	p.DiskGiB = (r.Inventory.TemplateDiskBytes + (1 << 30) - 1) >> 30
	return p, true
}
