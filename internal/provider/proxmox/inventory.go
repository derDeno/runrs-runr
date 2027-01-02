package proxmox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/derDeno/runrs-runr/internal/provider"
)

type Node struct {
	Node, Status string
	MaxCPU       int
	MaxMem       int64
}
type Guest struct {
	Type, Node, Status, Pool string
	VMID                     int
	Template                 Flag
}
type Storage struct {
	Storage, Content string
	Active, Enabled  Flag
	Avail            int64
}
type Network struct {
	Iface, Type string
	Active      Flag
	VLANAware   Flag   `json:"bridge_vlan_aware"`
	VLANs       string `json:"bridge_vids"`
}

func (n Network) permits(tag int) bool {
	if tag == 0 {
		return true
	}
	if !n.VLANAware {
		return false
	}
	if n.VLANs == "" {
		return true
	}
	for _, entry := range strings.Fields(n.VLANs) {
		start, end, ranged := strings.Cut(entry, "-")
		if !ranged {
			end = start
		}
		low, errLow := strconv.Atoi(start)
		high, errHigh := strconv.Atoi(end)
		if errLow == nil && errHigh == nil && low <= tag && tag <= high {
			return true
		}
	}
	return false
}

// Complete stays false: /cluster/resources is filtered by the caller's ACLs.
// Do not use this view to conclude that an instance has disappeared.
type Inventory struct {
	Complete          bool
	Nodes             []Node
	Guests            []Guest
	Storage           *Storage
	Network           *Network
	TemplateDiskBytes int64
}

func (c *Client) inventory(ctx context.Context, r *Report, replacing bool) error {
	t, inv := r.Target, &r.Inventory
	if err := c.get(ctx, "/nodes", nil, &inv.Nodes); err != nil {
		return fmt.Errorf("nodes: %w", err)
	}
	online := false
	for _, n := range inv.Nodes {
		if n.Node == t.Node && n.Status == "online" {
			online = true
			if n.MaxCPU > 0 && t.Cores > n.MaxCPU || n.MaxMem > 0 && int64(t.MemoryMiB) > n.MaxMem>>20 {
				r.Issues = append(r.Issues, "hardware exceeds node capacity")
			}
		}
	}
	if !online {
		r.Issues = append(r.Issues, "node offline or not visible")
	}
	var pools []struct{ PoolID string }
	if err := c.get(ctx, "/pools", nil, &pools); err != nil {
		return fmt.Errorf("pools: %w", err)
	}
	if !slices.ContainsFunc(pools, func(p struct{ PoolID string }) bool { return p.PoolID == t.Pool }) {
		r.Issues = append(r.Issues, "resource pool not visible")
	}
	var resources []Guest
	if err := c.get(ctx, "/cluster/resources", url.Values{"type": {"vm"}}, &resources); err != nil {
		return fmt.Errorf("guests: %w", err)
	}
	template, occupied := false, false
	seen := map[int]bool{}
	for _, g := range resources {
		if g.Type != "qemu" && g.Type != "lxc" || g.VMID <= 0 || g.Node == "" || seen[g.VMID] {
			return ErrResponse
		}
		seen[g.VMID] = true
		inv.Guests = append(inv.Guests, g)
		if g.VMID == t.VMID {
			occupied = true
		}
		if g.VMID == t.TemplateID && g.Type == "qemu" && g.Node == t.Node && g.Template && g.Status == "stopped" {
			template = true
		}
	}
	if !template {
		r.Issues = append(r.Issues, "stopped QEMU template not visible on target node")
	}
	if occupied {
		if !replacing {
			r.Issues = append(r.Issues, "target VMID in use")
		}
	} else {
		var next json.Number
		id := strconv.Itoa(t.VMID)
		if err := c.get(ctx, "/cluster/nextid", url.Values{"vmid": {id}}, &next); err != nil {
			return fmt.Errorf("target VMID not confirmed: %w", err)
		}
		if next.String() != id {
			return fmt.Errorf("unexpected target VMID: %w", provider.ErrConflict)
		}
		r.TargetIDAvailable = true
	}
	if !online {
		return nil
	}
	base := "/nodes/" + t.Node
	if t.CPUModel != "" {
		var models []struct {
			Name   string
			Custom Flag
		}
		if err := c.get(ctx, base+"/capabilities/qemu/cpu", nil, &models); err != nil {
			return err
		}
		ok := false
		for _, model := range models {
			if model.Name == t.CPUModel && !model.Custom {
				ok = true
			}
		}
		if !ok {
			r.Issues = append(r.Issues, "CPU model unavailable")
		}
	}
	var stores []Storage
	if err := c.get(ctx, base+"/storage", nil, &stores); err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	for _, s := range stores {
		if s.Storage == t.Storage {
			inv.Storage = &s
		}
	}
	s := inv.Storage
	if s == nil || !bool(s.Enabled) || !bool(s.Active) || !slices.Contains(strings.Split(s.Content, ","), "images") {
		r.Issues = append(r.Issues, "image storage unavailable")
	} else if s.Avail < (t.DiskGiB+int64(t.ReserveGiB))<<30 {
		r.Issues = append(r.Issues, "insufficient free storage")
	}
	var networks []Network
	if err := c.get(ctx, base+"/network", nil, &networks); err != nil {
		return fmt.Errorf("network: %w", err)
	}
	for _, n := range networks {
		if n.Iface == t.Bridge {
			inv.Network = &n
		}
	}
	n := inv.Network
	if n == nil || n.Type != "bridge" || !bool(n.Active) || !n.permits(t.VLAN) {
		r.Issues = append(r.Issues, "local bridge unavailable or incompatible with VLAN")
	}
	if template {
		var config map[string]json.RawMessage
		if err := c.get(ctx, base+"/qemu/"+strconv.Itoa(t.TemplateID)+"/config", nil, &config); err != nil {
			return fmt.Errorf("template: %w", err)
		}
		checkTemplate(r, config)
	}
	return nil
}

var diskKey = regexp.MustCompile(`^(scsi|virtio|sata|ide|efidisk|tpmstate|unused)[0-9]+$`)
var diskSize = regexp.MustCompile(`(?:^|,)size=([0-9]+)([KMGT]?)(?:,|$)`)
var nicKey = regexp.MustCompile(`^net[0-9]+$`)

// Read only the fields needed for the single-disk pilot. Never export the
// raw configuration: it may contain descriptions, cloud-init data or keys.
func checkTemplate(r *Report, raw map[string]json.RawMessage) {
	var template Flag
	if json.Unmarshal(raw["template"], &template) != nil || !template || raw["lock"] != nil {
		r.Issues = append(r.Issues, "template changed or locked")
	}
	// A separate hotplug count could leave only part of the selected topology online.
	if (r.Target.Sockets != 0 || r.Target.CPUModel != "") && raw["vcpus"] != nil {
		r.Issues = append(r.Issues, "explicit CPU hotplug count conflicts with managed topology")
	}
	r.template = hardware(raw)
	checkDevices(r, raw)
}

func checkDevices(r *Report, raw map[string]json.RawMessage) {
	disks := 0
	for key, value := range raw {
		if !diskKey.MatchString(key) && !nicKey.MatchString(key) {
			continue
		}
		var spec string
		if json.Unmarshal(value, &spec) != nil {
			r.Issues = append(r.Issues, "invalid template device")
			continue
		}
		if nicKey.MatchString(key) {
			opts := map[string]string{}
			for _, opt := range strings.Split(spec, ",") {
				k, v, _ := strings.Cut(opt, "=")
				if _, dup := opts[k]; dup {
					r.Issues = append(r.Issues, "ambiguous NIC options")
				}
				opts[k] = v
			}
			tag := ""
			if r.Target.VLAN != 0 {
				tag = strconv.Itoa(r.Target.VLAN)
			}
			if r.Target.RequireFirewall && opts["firewall"] != "1" || opts["bridge"] != r.Target.Bridge || opts["tag"] != tag || opts["trunks"] != "" {
				r.Issues = append(r.Issues, "template NIC outside checked network")
			}
			continue
		}
		disks++
		if strings.HasPrefix(key, "unused") || strings.HasPrefix(key, "efidisk") || strings.HasPrefix(key, "tpmstate") || strings.Contains(spec, "media=cdrom") {
			r.Issues = append(r.Issues, "unsupported template drive")
			continue
		}
		match := diskSize.FindStringSubmatch(spec)
		if match == nil {
			continue
		}
		count, err := strconv.ParseInt(match[1], 10, 64)
		shift := 10 * (strings.Index("KMGT", match[2]) + 1)
		if match[2] == "" {
			shift = 0
		}
		if err == nil && count > 0 && count <= ((1<<63)-1)>>shift {
			r.Inventory.TemplateDiskBytes = count << shift
		}
	}
	if disks != 1 || r.Inventory.TemplateDiskBytes == 0 || r.Inventory.TemplateDiskBytes > r.Target.DiskGiB<<30 {
		r.Issues = append(r.Issues, "expected one sized template disk no larger than target")
	}
}

type RangeGuest struct {
	Guest
	Name string
}

// RangeInventory is ACL-filtered. Absence is never proof of deletion.
func (c *Client) RangeInventory(ctx context.Context, first, last, template int, node, tested string) (map[int]RangeGuest, error) {
	var version struct{ Version string }
	if err := c.get(ctx, "/version", nil, &version); err != nil {
		return nil, err
	}
	if version.Version != tested || tested == "" || first < 100 || last < first {
		return nil, provider.ErrConflict
	}
	var guests []RangeGuest
	if err := c.get(ctx, "/cluster/resources", url.Values{"type": {"vm"}}, &guests); err != nil {
		return nil, err
	}
	if guests == nil {
		return nil, provider.ErrUnknown
	}
	visible := false
	out := map[int]RangeGuest{}
	for _, v := range guests {
		if v.VMID == template && v.Type == "qemu" && v.Node == node && bool(v.Template) {
			visible = true
		}
		if v.VMID <= 0 {
			return nil, provider.ErrUnknown
		}
		if v.VMID < first || v.VMID > last {
			continue
		}
		if _, dup := out[v.VMID]; dup || v.Node == "" || v.Type == "" || v.Status == "" {
			return nil, provider.ErrConflict
		}
		out[v.VMID] = v
	}
	if !visible {
		return nil, provider.ErrUnknown
	}
	return out, nil
}
