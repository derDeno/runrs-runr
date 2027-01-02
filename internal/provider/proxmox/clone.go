package proxmox

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/derDeno/runrs-runr/internal/provider"
)

// Pilot binds a one-shot clone to an explicitly tested PVE release and scope.
type Pilot struct {
	Lifecycle                                      provider.Lifecycle `json:",omitzero"`
	ClusterScope, Owner, InstanceID, TestedVersion string
	FirstVMID, LastVMID                            int
}

type Hardware struct {
	Digest                    string
	Cores, Sockets, MemoryMiB int
	DiskBytes                 int64
	DiskSlot                  string
	NICs                      int
	AutoStart, Unsupported    bool
	SourceUUID                string
}

type Preview struct {
	// Informational only. The approval hash binds the target, not transient ACLs.
	Permissions       []Permission `json:"-"`
	AvailableBytes    int64        `json:"-"`
	Pilot             Pilot
	Target            Target
	Endpoint, TokenID string
	TrustBundleSHA256 string
	Template          Hardware
	Name, Description string
	Full              bool
	ResizePending     bool
}

func (p Preview) Approval() string {
	data, _ := json.Marshal(p)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

var digestPattern = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)
var uuidPattern = regexp.MustCompile(`(?i)(?:^|,)uuid=([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(?:,|$)`)

func hardware(raw map[string]json.RawMessage) Hardware {
	number := func(key string, fallback int) int {
		if raw[key] == nil {
			return fallback
		}
		var value json.Number
		if json.Unmarshal(raw[key], &value) != nil {
			return 0
		}
		n, err := strconv.Atoi(value.String())
		if err != nil {
			return 0
		}
		return n
	}
	h := Hardware{Cores: number("cores", 1), Sockets: number("sockets", 1), MemoryMiB: number("memory", 512)}
	_ = json.Unmarshal(raw["digest"], &h.Digest)
	var boot Flag
	h.AutoStart = raw["onboot"] != nil && (json.Unmarshal(raw["onboot"], &boot) != nil || bool(boot))
	var protection Flag
	h.Unsupported = raw["protection"] != nil && (json.Unmarshal(raw["protection"], &protection) != nil || bool(protection))
	var bios string
	if json.Unmarshal(raw["smbios1"], &bios) == nil {
		if match := uuidPattern.FindStringSubmatch(bios); match != nil {
			h.SourceUUID = match[1]
		}
	}
	for key := range raw {
		switch {
		case diskKey.MatchString(key):
			h.DiskSlot = key
		case nicKey.MatchString(key):
			h.NICs++
		case key == "args" || key == "hookscript" || key == "vmstate" || key == "ivshmem" || strings.HasPrefix(key, "hostpci") || strings.HasPrefix(key, "usb") || strings.HasPrefix(key, "virtiofs"):
			h.Unsupported = true
		}
	}
	return h
}

func (h Hardware) supported() bool {
	return digestPattern.MatchString(h.Digest) && h.Cores > 0 && h.Sockets == 1 && h.MemoryMiB > 0 && h.NICs == 1 && !h.AutoStart && !h.Unsupported
}

func (c *Client) Preview(ctx context.Context, t Target, p Pilot) (Preview, error) {
	return c.preview(ctx, t, p, false)
}

// PreviewReplacement permits a read-only plan while an old guest occupies
// the range. Submit always performs a fresh, strict Preview before claiming.
func (c *Client) PreviewReplacement(ctx context.Context, t Target, p Pilot) (Preview, error) {
	return c.preview(ctx, t, p, true)
}

func (c *Client) preview(ctx context.Context, t Target, p Pilot, replacing bool) (Preview, error) {
	if !p.Lifecycle.Valid() || !segment.MatchString(p.Owner) || !segment.MatchString(p.InstanceID) || !segment.MatchString(p.ClusterScope) ||
		p.FirstVMID < 100 || p.LastVMID > 999999999 || t.VMID < p.FirstVMID || t.VMID > p.LastVMID ||
		(t.TemplateID >= p.FirstVMID && t.TemplateID <= p.LastVMID) || !segment.MatchString(p.TestedVersion) {
		return Preview{}, provider.ErrInvalid
	}
	r, err := c.check(ctx, t, replacing)
	if err != nil {
		return Preview{}, err
	}
	if r.Version != p.TestedVersion {
		return Preview{}, errors.New("PVE version differs from tested pilot version")
	}
	h := r.template
	h.DiskBytes = r.Inventory.TemplateDiskBytes
	if !h.supported() {
		return Preview{}, errors.New("unsupported pilot template configuration")
	}
	name, description := markers(p, t, h)
	return Preview{
		AvailableBytes: r.Inventory.Storage.Avail, Permissions: r.Permissions, Pilot: p, Target: t, Endpoint: c.base, TokenID: c.token, TrustBundleSHA256: c.trust,
		Template: h, Name: name, Description: description, Full: true, ResizePending: h.DiskBytes < t.DiskGiB<<30,
	}, nil
}

func markers(p Pilot, t Target, h Hardware) (string, string) {
	instance := sha256.Sum256([]byte(p.InstanceID))
	return fmt.Sprintf("rr-%d-%x", t.VMID, instance[:10]), fmt.Sprintf("runrs owner=%s instance=%s generation=1 template=%d revision=%s", p.Owner, p.InstanceID, t.TemplateID, h.Digest)
}

// PoolApproval normalizes only the two values allocated by the controller.
// All hardware, trust, range and template fields remain bound to the preview.
func (v Preview) PoolApproval(seed string) string {
	if v.Target.VMID < v.Pilot.FirstVMID || v.Target.VMID > v.Pilot.LastVMID {
		return ""
	}
	name, desc := markers(v.Pilot, v.Target, v.Template)
	if v.Name != name || v.Description != desc {
		return ""
	}
	v.Pilot.InstanceID = seed
	v.Target.VMID = v.Pilot.FirstVMID
	v.Name, v.Description = markers(v.Pilot, v.Target, v.Template)
	return v.Approval()
}

func (c *Client) Matches(p Preview) bool {
	return p.Endpoint == c.base && p.TokenID == c.token && p.TrustBundleSHA256 == c.trust && p.Full
}

// Submit repeats all live checks, then requires the caller to commit the
// local claim before sending the only mutating request. Never retry a POST.
func (c *Client) Submit(ctx context.Context, t Target, p Pilot, approval string, claim func(Preview) error) (provider.OperationRef, error) {
	var empty provider.OperationRef
	if approval == "" || claim == nil {
		return empty, provider.ErrInvalid
	}
	plan, err := c.Preview(ctx, t, p)
	if err != nil {
		return empty, err
	}
	if approval != plan.Approval() {
		return empty, errors.New("clone preview changed or not approved")
	}
	form := url.Values{"newid": {strconv.Itoa(t.VMID)}, "name": {plan.Name}, "description": {plan.Description},
		"full": {"1"}, "storage": {t.Storage}, "pool": {t.Pool}}
	path := fmt.Sprintf("/nodes/%s/qemu/%d/clone", t.Node, t.TemplateID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, strings.NewReader(form.Encode()))
	if err != nil {
		return empty, provider.ErrInvalid
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := claim(plan); err != nil {
		return empty, err
	}
	var upid string
	if err := c.send(req, &upid); err != nil {
		return empty, errors.Join(provider.ErrUnknown, err)
	}
	ref := provider.OperationRef{Node: t.Node, ID: upid}
	if !c.validTask(t, ref, "qmclone", t.TemplateID) {
		return empty, errors.Join(provider.ErrUnknown, ErrResponse)
	}
	return ref, nil
}

var cloneTask = regexp.MustCompile(`^UPID:([A-Za-z0-9-]+):[A-Fa-f0-9]{8}:[A-Fa-f0-9]{8,9}:[A-Fa-f0-9]{8}:([a-z]+):([0-9]+):([^:/[:space:]]+):$`)

func (c *Client) validTask(t Target, ref provider.OperationRef, kind string, id int) bool {
	m := cloneTask.FindStringSubmatch(ref.ID)
	return m != nil && m[1] == ref.Node && ref.Node == t.Node && m[2] == kind && m[3] == strconv.Itoa(id) && m[4] == c.token
}

func (c *Client) CloneTask(ctx context.Context, t Target, ref provider.OperationRef) (provider.TaskStatus, error) {
	return c.task(ctx, t, ref, "qmclone", t.TemplateID)
}
func (c *Client) task(ctx context.Context, t Target, ref provider.OperationRef, kind string, id int) (provider.TaskStatus, error) {
	var status provider.TaskStatus
	if !c.validTask(t, ref, kind, id) {
		return status, provider.ErrConflict
	}
	var result struct{ UPID, Node, Status, ExitStatus string }
	if err := c.get(ctx, "/nodes/"+ref.Node+"/tasks/"+url.PathEscape(ref.ID)+"/status", nil, &result); err != nil {
		return status, err
	}
	if result.UPID != ref.ID || result.Node != ref.Node {
		return status, provider.ErrConflict
	}
	switch result.Status {
	case "running":
		return status, nil
	case "stopped":
		if result.ExitStatus == "" {
			return status, ErrResponse
		}
		return provider.TaskStatus{Done: true, Success: result.ExitStatus == "OK"}, nil
	default:
		return status, ErrResponse
	}
}

type Machine struct {
	MAC                          string `json:"-"`
	UUID, Volume, Digest, Status string
	Cores, MemoryMiB             int
	Sockets                      int
	CPUModel                     string
	DiskBytes                    int64
}

func (c *Client) VerifyClone(ctx context.Context, p Preview) (Machine, error) {
	m, err := c.inspect(ctx, p)
	if err != nil {
		return Machine{}, err
	}
	if m.Sockets != 1 || m.Status != "stopped" || m.Cores != p.Template.Cores || m.MemoryMiB != p.Template.MemoryMiB || m.DiskBytes != p.Template.DiskBytes {
		return Machine{}, provider.ErrConflict
	}
	return m, nil
}

// Require positive evidence from the resource list and QEMU config.
func (c *Client) inspect(ctx context.Context, p Preview) (Machine, error) {
	var vm Machine
	t := p.Target
	if !t.valid() || !c.Matches(p) {
		return Machine{}, provider.ErrInvalid
	}
	var guests []Guest
	if err := c.get(ctx, "/cluster/resources", url.Values{"type": {"vm"}}, &guests); err != nil {
		return Machine{}, err
	}
	found := false
	for _, g := range guests {
		if g.VMID != t.VMID {
			continue
		}
		if found || g.Node != t.Node || g.Type != "qemu" || g.Pool != t.Pool || bool(g.Template) || (g.Status != "stopped" && g.Status != "running") {
			return Machine{}, provider.ErrConflict
		}
		vm.Status = g.Status
		found = true
	}
	if !found {
		return Machine{}, provider.ErrUnknown
	}
	var source struct {
		Digest   string
		Template Flag
	}
	if err := c.get(ctx, fmt.Sprintf("/nodes/%s/qemu/%d/config", t.Node, t.TemplateID), nil, &source); err != nil {
		return Machine{}, err
	}
	if !source.Template || source.Digest != p.Template.Digest {
		return Machine{}, provider.ErrConflict
	}
	var raw map[string]json.RawMessage
	if err := c.get(ctx, fmt.Sprintf("/nodes/%s/qemu/%d/config", t.Node, t.VMID), nil, &raw); err != nil {
		return Machine{}, err
	}
	if raw["lock"] != nil {
		return Machine{}, provider.ErrUnknown
	}
	var name, description, disk string
	var template Flag
	if json.Unmarshal(raw["name"], &name) != nil || name != p.Name ||
		json.Unmarshal(raw["description"], &description) != nil || strings.TrimSpace(description) != p.Description ||
		raw["template"] != nil && (json.Unmarshal(raw["template"], &template) != nil || bool(template)) ||
		json.Unmarshal(raw[p.Template.DiskSlot], &disk) != nil || !strings.HasPrefix(strings.TrimPrefix(disk, "file="), t.Storage+":") {
		return Machine{}, provider.ErrConflict
	}
	r := Report{Target: t}
	checkDevices(&r, raw)
	h := hardware(raw)
	if (t.Sockets != 0 || t.CPUModel != "") && raw["vcpus"] != nil {
		return Machine{}, provider.ErrConflict
	}
	if len(r.Issues) > 0 || r.Inventory.TemplateDiskBytes < p.Template.DiskBytes || h.NICs != 1 || h.AutoStart || h.Unsupported ||
		h.Cores <= 0 || (h.Sockets != 1 && h.Sockets != max(1, t.Sockets)) || h.MemoryMiB <= 0 || !digestPattern.MatchString(h.Digest) ||
		h.SourceUUID == "" || strings.EqualFold(h.SourceUUID, p.Template.SourceUUID) || h.SourceUUID == "00000000-0000-0000-0000-000000000000" {
		return Machine{}, provider.ErrConflict
	}
	vm.Volume, _, _ = strings.Cut(strings.TrimPrefix(disk, "file="), ",")
	vm.MAC = nicMAC(raw)
	vm.Sockets = h.Sockets
	var cpu string
	if json.Unmarshal(raw["cpu"], &cpu) == nil && (cpu == "host" || cpu == "cputype=host") {
		vm.CPUModel = "host"
	}
	vm.Digest, vm.UUID, vm.Cores, vm.MemoryMiB, vm.DiskBytes = h.Digest, h.SourceUUID, h.Cores*h.Sockets, h.MemoryMiB, r.Inventory.TemplateDiskBytes
	return vm, nil
}

func nicMAC(raw map[string]json.RawMessage) string {
	var mac string
	for key, v := range raw {
		if !nicKey.MatchString(key) {
			continue
		}
		var spec string
		if json.Unmarshal(v, &spec) != nil {
			return ""
		}
		for _, opt := range strings.Split(spec, ",") {
			name, value, _ := strings.Cut(opt, "=")
			switch name {
			case "virtio", "e1000", "e1000e", "rtl8139", "vmxnet3", "macaddr":
				parsed, err := net.ParseMAC(value)
				if err != nil || len(parsed) != 6 || mac != "" {
					return ""
				}
				mac = parsed.String()
			}
		}
	}
	return mac
}

// A full clone must not inherit its template's address.
func (c *Client) GuestMAC(ctx context.Context, p Preview, pinned Machine) (string, error) {
	vm, err := c.VerifyAction(ctx, p, pinned, "start")
	if err != nil {
		return "", err
	}
	var raw map[string]json.RawMessage
	if err = c.get(ctx, "/nodes/"+p.Target.Node+"/qemu/"+strconv.Itoa(p.Target.TemplateID)+"/config", nil, &raw); err != nil {
		return "", err
	}
	var digest string
	source := nicMAC(raw)
	if json.Unmarshal(raw["digest"], &digest) != nil || digest != p.Template.Digest || source == "" || vm.MAC == "" || vm.MAC == source {
		return "", provider.ErrConflict
	}
	return vm.MAC, nil
}
