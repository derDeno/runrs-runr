package proxmox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/derDeno/runrs-runr/internal/provider"
)

var taskTypes = map[string]string{
	"resize": "resize", "start": "qmstart", "stop": "qmshutdown", "force-stop": "qmstop", "delete": "qmdestroy",
}

func (c *Client) ActionTask(ctx context.Context, t Target, action string, ref provider.OperationRef) (provider.TaskStatus, error) {
	kind, ok := taskTypes[action]
	if !ok {
		return provider.TaskStatus{}, provider.ErrInvalid
	}
	return c.task(ctx, t, ref, kind, t.VMID)
}

func (p Preview) DesiredHardware() (int, int) {
	cores, memory := p.Target.Cores, p.Target.MemoryMiB
	if cores == 0 {
		cores = p.Template.Cores
	}
	if memory == 0 {
		memory = p.Template.MemoryMiB
	}
	return cores, memory
}

func (t Target) path() string { return fmt.Sprintf("/nodes/%s/qemu/%d", t.Node, t.VMID) }

// Check the live process independently of the cached cluster inventory.
func (c *Client) live(ctx context.Context, p Preview, pinned Machine) (Machine, error) {
	var current struct {
		Status string
		VMID   int
	}
	if err := c.get(ctx, p.Target.path()+"/status/current", nil, &current); err != nil {
		return Machine{}, err
	}
	if current.VMID != p.Target.VMID {
		return Machine{}, provider.ErrConflict
	}
	vm, err := c.inspect(ctx, p)
	if err != nil {
		return Machine{}, err
	}
	if vm.UUID != pinned.UUID || vm.Volume != pinned.Volume {
		return Machine{}, provider.ErrConflict
	}
	if vm.Status != current.Status {
		return Machine{}, provider.ErrUnknown
	}
	return vm, nil
}

func (c *Client) version(ctx context.Context, p Preview) error {
	if !c.Matches(p) || !p.Target.valid() {
		return provider.ErrInvalid
	}
	var version struct{ Version string }
	if err := c.get(ctx, "/version", nil, &version); err != nil {
		return err
	}
	if version.Version != p.Pilot.TestedVersion {
		return provider.ErrConflict
	}
	return nil
}

// Mutate issues at most one write. Persist the operation after all preconditions
// pass but before handing the request to the transport.
func (c *Client) Mutate(ctx context.Context, p Preview, pinned Machine, action string, claim func() error) (provider.OperationRef, error) {
	var empty provider.OperationRef
	if err := c.version(ctx, p); err != nil {
		return empty, err
	}
	t := p.Target
	if action == "delete" || action == "start" || action == "resize" {
		if err := c.checkVolume(ctx, t, pinned.Volume, false); err != nil {
			return empty, err
		}
	}
	if action == "delete" {
		var snapshots []struct{ Name string }
		if err := c.get(ctx, t.path()+"/snapshot", nil, &snapshots); err != nil {
			return empty, err
		}
		if len(snapshots) != 1 || snapshots[0].Name != "current" {
			return empty, provider.ErrConflict
		}
	}
	vm, err := c.live(ctx, p, pinned)
	if err != nil {
		return empty, err
	}
	running := action == "stop" || action == "force-stop"
	if vm.Digest != pinned.Digest || (vm.Status == "running") != running {
		return empty, provider.ErrConflict
	}
	cores, memory := p.DesiredHardware()
	method, path := http.MethodPost, t.path()
	form := url.Values{}
	switch action {
	case "configure":
		method = http.MethodPut
		path += "/config"
		form = url.Values{"digest": {vm.Digest}, "cores": {strconv.Itoa(cores / max(t.Sockets, 1))}, "sockets": {strconv.Itoa(max(t.Sockets, 1))}, "memory": {strconv.Itoa(memory)}, "onboot": {"0"}}
		if t.CPUModel != "" {
			form.Set("cpu", t.CPUModel)
		}
	case "resize":
		if vm.DiskBytes >= t.DiskGiB<<30 {
			return empty, provider.ErrConflict
		}
		if err := c.capacity(ctx, t, ((t.DiskGiB+int64(t.ReserveGiB))<<30)-vm.DiskBytes); err != nil {
			return empty, err
		}
		method = http.MethodPut
		path += "/resize"
		form = url.Values{"disk": {p.Template.DiskSlot}, "size": {strconv.FormatInt(t.DiskGiB, 10) + "G"}, "digest": {vm.Digest}}
	case "start":
		if vm.DiskBytes != t.DiskGiB<<30 || !vm.matchesCPU(p.Target, cores) || vm.MemoryMiB != memory {
			return empty, provider.ErrConflict
		}
		path += "/status/start"
	case "stop":
		path += "/status/shutdown"
		form.Set("timeout", "60")
	case "force-stop":
		path += "/status/stop"
	case "delete":
		// No purge, skiplock, or destroy-unreferenced-disks.
		method = http.MethodDelete
	default:
		return empty, provider.ErrInvalid
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, strings.NewReader(form.Encode()))
	if err != nil || claim == nil {
		return empty, provider.ErrInvalid
	}
	if len(form) > 0 {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if err := claim(); err != nil {
		return empty, err
	}
	var upid string
	if action == "configure" {
		if err := c.send(req, nil); err != nil {
			return empty, errors.Join(provider.ErrUnknown, err)
		}
		return empty, nil
	}
	if err := c.send(req, &upid); err != nil {
		return empty, errors.Join(provider.ErrUnknown, err)
	}
	ref := provider.OperationRef{Node: t.Node, ID: upid}
	if !c.validTask(t, ref, taskTypes[action], t.VMID) {
		return empty, provider.ErrConflict
	}
	return ref, nil
}

func (c *Client) capacity(ctx context.Context, t Target, need int64) error {
	var status struct {
		Active Flag
		Avail  int64
	}
	if err := c.get(ctx, "/nodes/"+t.Node+"/storage/"+t.Storage+"/status", nil, &status); err != nil {
		return err
	}
	if !status.Active || status.Avail < need {
		return provider.ErrCapacity
	}
	return nil
}

// Content listings can be filtered after the VM loses its pool membership.
// Re-check effective visibility, including after deletion.
func (c *Client) checkVolume(ctx context.Context, t Target, volume string, deleted bool) error {
	id := strconv.Itoa(t.VMID)
	storage := "/storage/" + t.Storage
	guest := "/vms/" + id
	rights := map[string]map[string]Flag{}
	for _, path := range []string{storage, guest} {
		var data map[string]map[string]Flag
		if err := c.get(ctx, "/access/permissions", url.Values{"path": {path}}, &data); err != nil {
			return err
		}
		rights[path] = data[path]
	}
	_, admin := rights[storage]["Datastore.Allocate"]
	_, audit := rights[storage]["Datastore.Audit"]
	_, disk := rights[guest]["VM.Config.Disk"]
	if !admin && !(audit && disk) {
		return provider.ErrPermission
	}
	if err := c.capacity(ctx, t, 0); err != nil {
		return err
	}
	var images []struct {
		VolID string
		VMID  int
	}
	if err := c.get(ctx, "/nodes/"+t.Node+"/storage/"+t.Storage+"/content", url.Values{"content": {"images"}, "vmid": {id}}, &images); err != nil {
		return err
	}
	if deleted {
		if len(images) > 0 {
			return provider.ErrUnknown
		}
		return nil
	}
	if len(images) != 1 || images[0].VMID != t.VMID || images[0].VolID != volume {
		return provider.ErrConflict
	}
	return nil
}

func (c *Client) VerifyAction(ctx context.Context, p Preview, pinned Machine, action string) (Machine, error) {
	t := p.Target
	if action == "delete" {
		if err := c.version(ctx, p); err != nil {
			return Machine{}, err
		}
		var id json.Number
		if err := c.get(ctx, "/cluster/nextid", url.Values{"vmid": {strconv.Itoa(t.VMID)}}, &id); err != nil {
			return Machine{}, err
		}
		if id.String() != strconv.Itoa(t.VMID) {
			return Machine{}, provider.ErrConflict
		}
		var guests []Guest
		if err := c.get(ctx, "/cluster/resources", url.Values{"type": {"vm"}}, &guests); err != nil {
			return Machine{}, err
		}
		for _, guest := range guests {
			if guest.VMID == t.VMID {
				return Machine{}, provider.ErrUnknown
			}
		}
		return pinned, c.checkVolume(ctx, t, pinned.Volume, true)
	}
	vm, err := c.live(ctx, p, pinned)
	if err != nil {
		return Machine{}, err
	}
	cores, memory := p.DesiredHardware()
	if action != "configure" && action != "resize" && vm.Digest != pinned.Digest {
		return Machine{}, provider.ErrConflict
	}
	switch action {
	case "configure", "resize":
		wantDisk := p.Template.DiskBytes
		if action == "resize" {
			wantDisk = t.DiskGiB << 30
		}
		if vm.Status != "stopped" || !vm.matchesCPU(p.Target, cores) || vm.MemoryMiB != memory || vm.DiskBytes != wantDisk {
			return Machine{}, provider.ErrUnknown
		}
	case "start":
		if !vm.matchesCPU(p.Target, cores) || vm.MemoryMiB != memory || vm.DiskBytes != p.Target.DiskGiB<<30 || vm.Status != "running" {
			return Machine{}, provider.ErrUnknown
		}
	case "stop", "force-stop":
		if vm.Status != "stopped" {
			return Machine{}, provider.ErrUnknown
		}
	default:
		return Machine{}, provider.ErrInvalid
	}
	return vm, nil
}

func (vm Machine) matchesCPU(t Target, total int) bool {
	return vm.Cores == total && vm.Sockets == max(1, t.Sockets) && (t.CPUModel == "" || t.CPUModel == vm.CPUModel)
}
