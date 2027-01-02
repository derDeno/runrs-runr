// Package libvirt implements a single-slot local KVM pool. A persistent raw
// copy backs a transient domain. Nothing is defined for autostart.
package libvirt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
)

type Config struct {
	Node, Pool, Directory, Template, SHA256, UUID string
	Resources                                     provider.Resources
}

type Client struct {
	cfg Config
	run func(context.Context, ...string) (string, error)
}

var _ provider.Provider = (*Client)(nil)
var name = regexp.MustCompile("^[a-z][a-z0-9-]{0,40}$")
var hostname = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$")
var uuid = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")

func New(c Config) (*Client, error) {
	r := c.Resources
	if !r.ValidHardware("libvirt") || !hostname.MatchString(c.Node) || !name.MatchString(c.Pool) || !name.MatchString(r.Network) || !uuid.MatchString(c.UUID) ||
		!filepath.IsAbs(c.Directory) || !filepath.IsAbs(c.Template) || len(c.SHA256) != 64 || r.CPUs < 1 || r.CPUs > 256 || r.MemoryMiB < 512 || r.MemoryMiB > 1048576 || r.DiskGiB < 1 || r.DiskGiB > 65536 {
		return nil, provider.ErrInvalid
	}
	if _, err := hex.DecodeString(c.SHA256); err != nil || strings.ToLower(c.SHA256) != c.SHA256 {
		return nil, provider.ErrInvalid
	}
	p := &Client{cfg: c, run: virsh}
	if len(p.path(".sock")) >= 104 {
		return nil, provider.ErrInvalid
	}
	return p, nil
}

func virsh(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/virsh", append([]string{"--connect", "qemu:///system"}, args...)...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("virsh %s: %w", args[0], provider.ErrTemporary)
	}
	return strings.TrimSpace(string(out)), nil
}

func (p *Client) path(ext string) string { return filepath.Join(p.cfg.Directory, "rr-"+p.cfg.UUID+ext) }
func (p *Client) Spec() provider.Spec {
	c := p.cfg
	return provider.Spec{Target: provider.InstanceRef{Node: c.Node, ExternalID: c.UUID}, TemplateRevision: c.SHA256, Storage: c.Directory, ResourcePool: c.Pool}
}

func (p *Client) Probe(ctx context.Context) (provider.Capabilities, error) {
	var empty provider.Capabilities
	node, err := p.run(ctx, "hostname")
	if err != nil {
		return empty, err
	}
	if node != p.cfg.Node {
		return empty, provider.ErrConflict
	}
	raw, err := p.run(ctx, "domcapabilities", "--virttype", "kvm", "--arch", "x86_64", "--machine", "q35")
	if err != nil {
		return empty, err
	}
	if err := checkCPU(raw, p.cfg.Resources); err != nil {
		return empty, err
	}
	dir := p.cfg.Directory
	real, err := filepath.EvalSymlinks(dir)
	info, e := os.Stat(dir)
	if err != nil || real != dir || e != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
		return empty, provider.ErrInvalid
	}
	return provider.Capabilities{Architectures: []string{"amd64"}, CloneModes: []string{"full"}, Networks: []string{p.cfg.Resources.Network}, IdentityMethods: []string{"virtio-serial"}}, nil
}

func (p *Client) Validate(ctx context.Context, s provider.Spec) (provider.Plan, error) {
	var plan provider.Plan
	if s != p.Spec() {
		return plan, provider.ErrInvalid
	}
	if p.cfg.Resources.ReserveGiB > 0 {
		if err := CheckSpace(p.cfg, 1); err != nil {
			return plan, err
		}
	}
	inv, err := p.Inventory(ctx, provider.Filter{})
	if err != nil {
		return plan, err
	}
	if len(inv.Instances) != 0 || !inv.Complete {
		return plan, provider.ErrConflict
	}
	networks, err := p.run(ctx, "net-list", "--name")
	if err != nil {
		return plan, err
	}
	for _, network := range strings.Fields(networks) {
		if network == p.cfg.Resources.Network {
			st, err := os.Lstat(p.cfg.Template)
			size := int64(p.cfg.Resources.DiskGiB) << 30
			if err != nil || !st.Mode().IsRegular() || st.Size() < 512 || st.Size() > size || st.Mode().Perm()&0022 != 0 {
				return plan, provider.ErrInvalid
			}
			return provider.Plan{Spec: s, RequiredBytes: size}, nil
		}
	}
	return plan, provider.ErrInvalid
}

func (p *Client) copy(ctx context.Context, out io.Writer) error {
	st, err := os.Lstat(p.cfg.Template)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || st.Size() < 512 || st.Size() > int64(p.cfg.Resources.DiskGiB)<<30 {
		return provider.ErrInvalid
	}
	src, err := os.Open(p.cfg.Template)
	if err != nil {
		return err
	}
	defer src.Close()
	opened, err := src.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return provider.ErrConflict
	}
	h := sha256.New()
	w := io.MultiWriter(out, h)
	buf := make([]byte, 1024*1024)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, e := src.Read(buf)
		total += int64(n)
		if total > int64(p.cfg.Resources.DiskGiB)<<30 {
			return provider.ErrInvalid
		}
		if n > 0 {
			if _, err = w.Write(buf[:n]); err != nil {
				return err
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != p.cfg.SHA256 {
		return provider.ErrConflict
	}
	return nil
}

func (p *Client) VerifyTemplate(ctx context.Context) error { return p.copy(ctx, io.Discard) }

func (p *Client) Create(ctx context.Context, r provider.CreateRequest) (provider.Operation, error) {
	var op provider.Operation
	if r.RequestID == "" || r.Identity.Generation != 1 || r.Identity.OwnerID == "" || r.Identity.InstanceID == "" {
		return op, provider.ErrInvalid
	}
	plan, err := p.Validate(ctx, r.Spec)
	if err != nil {
		return op, err
	}
	f, err := os.OpenFile(p.path(".raw"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return op, err
	}
	defer f.Close()
	if err = p.copy(ctx, f); err != nil {
		return op, err
	}
	if err = f.Truncate(plan.RequiredBytes); err != nil {
		return op, err
	}
	if err = f.Sync(); err != nil {
		return op, err
	}
	if err = f.Close(); err != nil {
		return op, err
	}
	// A second name pins the original inode even if the configured path is replaced.
	if err = os.Link(p.path(".raw"), p.path(".pin")); err != nil {
		return op, err
	}
	m, err := os.OpenFile(p.path(".json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return op, err
	}
	defer m.Close()
	if err = json.NewEncoder(m).Encode(record{p.cfg, r}); err != nil {
		return op, err
	}
	if err = m.Sync(); err != nil {
		return op, err
	}
	dir, err := os.Open(p.cfg.Directory)
	if err != nil {
		return op, err
	}
	defer dir.Close()
	return op, dir.Sync()
}

type record struct {
	Config  Config
	Request provider.CreateRequest
}

func (p *Client) Inspect(ctx context.Context, ref provider.InstanceRef) (provider.Observation, error) {
	inv, err := p.Inventory(ctx, provider.Filter{})
	if err != nil {
		return provider.Observation{}, err
	}
	if !inv.Complete || len(inv.Instances) != 1 || inv.Instances[0].Ref != ref {
		return provider.Observation{}, provider.ErrConflict
	}
	return inv.Instances[0], nil
}
func (p *Client) Task(context.Context, provider.OperationRef) (provider.TaskStatus, error) {
	return provider.TaskStatus{}, provider.ErrInvalid
}
