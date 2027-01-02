package libvirt

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/provider"
)

const port = "org.runrs.identity.0"

func (p *Client) domain(v provider.Observation) string {
	var path bytes.Buffer
	xml.EscapeText(&path, []byte(p.path(".raw")))
	var sock bytes.Buffer
	xml.EscapeText(&sock, []byte(p.path(".sock")))
	cpu := ""
	r := v.Resources
	if r.CPUModel != "" || r.Sockets > 0 {
		cpu = "<cpu>"
		if r.CPUModel == "host" {
			cpu = `<cpu mode="host-passthrough">`
		}
		if r.Sockets > 0 {
			cpu += fmt.Sprintf(`<topology sockets="%d" cores="%d" threads="1"/>`, r.Sockets, r.CPUs/r.Sockets)
		}
		cpu += "</cpu>"
	}
	return fmt.Sprintf(`<domain type="kvm">
 <name>rr-%s</name><uuid>%s</uuid>
 <metadata><owner xmlns="urn:runrs:libvirt:1">%s</owner></metadata>
 <memory unit="MiB">%d</memory><vcpu>%d</vcpu>%s
 <os><type arch="x86_64" machine="q35">hvm</type></os>
 <features><acpi/><apic/></features>
 <on_reboot>destroy</on_reboot>
 <devices>
 <disk type="file" device="disk"><driver name="qemu" type="raw"/><source file="%s"/><target dev="vda" bus="virtio"/></disk>
 <interface type="network"><source network="%s"/><model type="virtio"/></interface>
 <channel type="unix"><source mode="bind" path="%s"/><target type="virtio" name="%s"/></channel>
 </devices></domain>`, v.UUID, v.UUID, marker(v), v.Resources.MemoryMiB, v.Resources.CPUs, cpu, path.String(), v.Resources.Network, sock.String(), port)
}
func marker(v provider.Observation) string {
	v.Running = false
	raw, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

type domainXML struct {
	CPU struct {
		Mode     string `xml:"mode,attr"`
		Topology struct {
			Sockets int `xml:"sockets,attr"`
			Cores   int `xml:"cores,attr"`
			Threads int `xml:"threads,attr"`
		} `xml:"topology"`
	} `xml:"cpu"`
	Name   string `xml:"name"`
	CPUs   int    `xml:"vcpu"`
	Memory struct {
		Unit  string `xml:"unit,attr"`
		Value int64  `xml:",chardata"`
	} `xml:"memory"`
	UUID     string `xml:"uuid"`
	Metadata struct {
		Owner string `xml:"urn:runrs:libvirt:1 owner"`
	} `xml:"metadata"`
	Disks []struct {
		Kind   string `xml:"type,attr"`
		Driver struct {
			Format string `xml:"type,attr"`
		} `xml:"driver"`
		Source struct {
			File string `xml:"file,attr"`
		} `xml:"source"`
	} `xml:"devices>disk"`
	NICs []struct {
		MAC struct {
			Address string `xml:"address,attr"`
		} `xml:"mac"`
		Source struct {
			Network string `xml:"network,attr"`
		} `xml:"source"`
	} `xml:"devices>interface"`
	Channels []struct {
		Source struct {
			Path string `xml:"path,attr"`
		} `xml:"source"`
		Target struct {
			Name string `xml:"name,attr"`
		} `xml:"target"`
	} `xml:"devices>channel"`
}

func (p *Client) checkDomain(ctx context.Context, v provider.Observation) (bool, error) {
	ids, err := p.run(ctx, "list", "--all", "--uuid")
	if err != nil {
		return false, err
	}
	found := false
	for _, id := range strings.Fields(ids) {
		if len(id) != 36 || strings.HasPrefix(id, "-") {
			return false, provider.ErrUnknown
		}
		raw, err := p.run(ctx, "dumpxml", id)
		if err != nil {
			return false, err
		}
		var d domainXML
		if xml.Unmarshal([]byte(raw), &d) != nil || d.UUID != id || d.Name == "" {
			return false, provider.ErrUnknown
		}
		if id != p.cfg.UUID {
			if d.Name == "rr-"+p.cfg.UUID {
				return false, provider.ErrConflict
			}
			for _, disk := range d.Disks {
				if disk.Source.File == p.path(".raw") || disk.Source.File == p.path(".pin") {
					return false, provider.ErrConflict
				}
			}
			continue
		}
		mem := int64(v.Resources.MemoryMiB)
		switch d.Memory.Unit {
		case "KiB", "":
			mem *= 1024
		case "MiB":
		default:
			return false, provider.ErrConflict
		}
		r, top := v.Resources, d.CPU.Topology
		if r.CPUModel == "host" && d.CPU.Mode != "host-passthrough" || r.Sockets > 0 && (top.Sockets != r.Sockets || top.Cores != r.CPUs/r.Sockets || top.Threads != 1) {
			return false, provider.ErrConflict
		}
		if d.Memory.Value != mem || d.CPUs != v.Resources.CPUs || found || v.UUID == "" || d.Name != "rr-"+id || d.Metadata.Owner != marker(v) || len(d.Disks) != 1 || d.Disks[0].Kind != "file" || d.Disks[0].Driver.Format != "raw" || d.Disks[0].Source.File != p.path(".raw") ||
			len(d.NICs) != 1 || d.NICs[0].Source.Network != v.Resources.Network || len(d.Channels) != 1 || d.Channels[0].Source.Path != p.path(".sock") || d.Channels[0].Target.Name != port {
			return false, provider.ErrConflict
		}
		state, err := p.run(ctx, "domstate", id)
		if err != nil {
			return false, err
		}
		if state != "running" {
			return false, provider.ErrUnknown
		}
		found = true
	}
	return found, nil
}

// Inventory covers only the configured slot. A partial write or ambiguous
// domain is never interpreted as an available slot.
func (p *Client) Inventory(ctx context.Context, f provider.Filter) (provider.Inventory, error) {
	var inv provider.Inventory
	if _, err := p.Probe(ctx); err != nil {
		return inv, err
	}
	if f.Node != "" && f.Node != p.cfg.Node {
		return inv, provider.ErrInvalid
	}
	var v provider.Observation
	meta, e := os.Lstat(p.path(".json"))
	disk, de := os.Lstat(p.path(".raw"))
	pin, pe := os.Lstat(p.path(".pin"))
	if !errors.Is(e, os.ErrNotExist) || !errors.Is(de, os.ErrNotExist) || !errors.Is(pe, os.ErrNotExist) {
		if e != nil || de != nil || pe != nil || !meta.Mode().IsRegular() || meta.Mode().Perm()&0077 != 0 || meta.Size() > 16384 || !disk.Mode().IsRegular() || !os.SameFile(pin, disk) || disk.Size() != int64(p.cfg.Resources.DiskGiB)<<30 {
			return inv, provider.ErrConflict
		}
		raw, err := os.ReadFile(p.path(".json"))
		var m record
		if err != nil || json.Unmarshal(raw, &m) != nil || m.Config != p.cfg || m.Request.Spec != p.Spec() || m.Request.RequestID == "" || m.Request.Identity.Generation != 1 || m.Request.Identity.OwnerID == "" || m.Request.Identity.InstanceID == "" {
			return inv, provider.ErrConflict
		}
		v = provider.Observation{Resources: p.cfg.Resources, Ref: p.Spec().Target, Identity: m.Request.Identity, UUID: p.cfg.UUID, ResourcePool: p.cfg.Pool, TemplateRevision: p.cfg.SHA256, CloneComplete: true}
	}
	running, err := p.checkDomain(ctx, v)
	if err != nil {
		return inv, err
	}
	if !running {
		// Losing visibility of a live domain must not turn it into a stopped VM.
		if _, e := os.Lstat(p.path(".sock")); !errors.Is(e, os.ErrNotExist) {
			return inv, provider.ErrUnknown
		}
	}
	if v.UUID != "" {
		v.Running = running
		inv.Instances = []provider.Observation{v}
	}
	inv.At = time.Now()
	inv.Complete = true
	return inv, nil
}

func (p *Client) verify(ctx context.Context, r provider.InstanceRequest, running bool) error {
	v, err := p.Inspect(ctx, r.Instance.Ref)
	if err != nil {
		return err
	}
	if r.RequestID == "" || r.Instance != v || v.Running != running {
		return provider.ErrConflict
	}
	return nil
}

// Resources are fixed by the approved plan, before the first boot.
func (p *Client) Configure(ctx context.Context, r provider.ChangeRequest) (provider.Operation, error) {
	if r.Resources != p.cfg.Resources {
		return provider.Operation{}, provider.ErrInvalid
	}
	return provider.Operation{}, p.verify(ctx, r.InstanceRequest, false)
}
func (p *Client) Start(ctx context.Context, r provider.InstanceRequest) (provider.Operation, error) {
	var op provider.Operation
	if err := p.verify(ctx, r, false); err != nil {
		return op, err
	}
	if _, err := os.Lstat(p.path(".sock")); !errors.Is(err, os.ErrNotExist) {
		return op, provider.ErrConflict
	}
	f, err := os.CreateTemp("", "rr-domain-*.xml")
	if err != nil {
		return op, err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(p.domain(r.Instance))
	if e := f.Close(); err != nil || e != nil {
		return op, errors.Join(err, e)
	}
	if _, err = p.run(ctx, "create", f.Name(), "--validate"); err != nil {
		return op, errors.Join(provider.ErrUnknown, err)
	}
	r.Instance.Running = true
	return op, p.verify(ctx, r, true)
}
func (p *Client) Stop(ctx context.Context, r provider.InstanceRequest) (provider.Operation, error) {
	var op provider.Operation
	if err := p.verify(ctx, r, true); err != nil {
		return op, err
	}
	if _, err := p.run(ctx, "shutdown", r.Instance.UUID, "--mode", "acpi"); err != nil {
		return op, errors.Join(provider.ErrUnknown, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	r.Instance.Running = false
	for {
		if err := p.verify(ctx, r, false); err == nil {
			return op, nil
		}
		select {
		case <-ctx.Done():
			return op, provider.ErrUnknown
		case <-time.After(time.Second):
		}
	}
}
func (p *Client) Delete(ctx context.Context, r provider.InstanceRequest) (provider.Operation, error) {
	var op provider.Operation
	if err := p.verify(ctx, r, false); err != nil {
		return op, err
	}
	dir, err := os.Open(p.cfg.Directory)
	if err != nil {
		return op, err
	}
	defer dir.Close()
	for _, ext := range []string{".raw", ".pin", ".json"} {
		if err := os.Remove(p.path(ext)); err != nil {
			return op, errors.Join(provider.ErrUnknown, err)
		}
	}
	return op, dir.Sync()
}

// The guest publishes only its public identity on a dedicated virtio port.
// The host never writes to the port and has no guest-file API.
func (p *Client) Identity(ctx context.Context, r provider.InstanceRequest) (bootstrap.Identity, error) {
	var empty bootstrap.Identity
	if err := p.verify(ctx, r, true); err != nil {
		return empty, err
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", p.path(".sock"))
	if err != nil {
		return empty, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := conn.SetReadDeadline(time.Now().Add(45 * time.Second)); err != nil {
		return empty, err
	}
	line, err := bufio.NewReader(io.LimitReader(conn, bootstrap.MaxBytes+1)).ReadBytes('\n')
	if err != nil {
		return empty, bootstrap.ErrIdentity
	}
	return bootstrap.Parse(line[:len(line)-1], r.Instance.UUID)
}

func (p *Client) GuestMAC(ctx context.Context, r provider.InstanceRequest) (string, error) {
	if err := p.verify(ctx, r, true); err != nil {
		return "", err
	}
	raw, err := p.run(ctx, "dumpxml", p.cfg.UUID)
	if err != nil {
		return "", err
	}
	var d domainXML
	if xml.Unmarshal([]byte(raw), &d) != nil || d.UUID != p.cfg.UUID || d.Metadata.Owner != marker(r.Instance) || len(d.NICs) != 1 || d.NICs[0].Source.Network != p.cfg.Resources.Network {
		return "", provider.ErrConflict
	}
	mac, err := net.ParseMAC(d.NICs[0].MAC.Address)
	if err != nil || len(mac) != 6 {
		return "", provider.ErrConflict
	}
	return mac.String(), nil
}
