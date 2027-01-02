package libvirt

import (
	"context"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/derDeno/runrs-runr/internal/provider"
	"golang.org/x/sys/unix"
)

func available(dir string) (int64, error) {
	var fs unix.Statfs_t
	if unix.Statfs(dir, &fs) != nil {
		return 0, provider.ErrUnknown
	}
	return int64(uint64(fs.Bavail) * uint64(fs.Bsize) >> 30), nil
}

func CheckSpace(c Config, count int) error {
	if count < 1 || count > 10000 {
		return provider.ErrInvalid
	}
	dir := c.Directory
	if _, e := os.Lstat(dir); errors.Is(e, os.ErrNotExist) {
		dir = filepath.Dir(dir)
	}
	if real, e := filepath.EvalSymlinks(dir); e != nil || real != dir {
		return provider.ErrInvalid
	}
	free, err := available(dir)
	if err != nil {
		return err
	}
	if free < int64(c.Resources.DiskGiB)*int64(count)+int64(c.Resources.ReserveGiB) {
		return provider.ErrCapacity
	}
	return nil
}

type capabilities struct {
	VCPU struct {
		Max int `xml:"max,attr"`
	} `xml:"vcpu"`
	Modes []struct {
		Name      string `xml:"name,attr"`
		Supported string `xml:"supported,attr"`
	} `xml:"cpu>mode"`
}

func checkCPU(raw string, r provider.Resources) error {
	if r.CPUModel == "" && r.Sockets == 0 {
		return nil
	}
	var caps capabilities
	if xml.Unmarshal([]byte(raw), &caps) != nil || caps.VCPU.Max > 0 && caps.VCPU.Max < r.CPUs {
		return provider.ErrInvalid
	}
	if r.CPUModel == "" {
		return nil
	}
	for _, mode := range caps.Modes {
		if mode.Name == "host-passthrough" && mode.Supported == "yes" {
			return nil
		}
	}
	return provider.ErrInvalid
}

var imageName = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,47}$")

func Discover(ctx context.Context, root string) (provider.Catalog, error) {
	return discover(ctx, root, virsh)
}
func discover(ctx context.Context, root string, run func(context.Context, ...string) (string, error)) (provider.Catalog, error) {
	var out provider.Catalog
	if !filepath.IsAbs(root) || root == "/" {
		return out, provider.ErrInvalid
	}
	node, err := run(ctx, "hostname")
	if err != nil || !hostname.MatchString(node) {
		return out, provider.ErrUnknown
	}
	raw, err := run(ctx, "domcapabilities", "--virttype", "kvm", "--arch", "x86_64", "--machine", "q35")
	var caps capabilities
	if err != nil || xml.Unmarshal([]byte(raw), &caps) != nil {
		return out, provider.ErrUnknown
	}
	nets, err := run(ctx, "net-list", "--name")
	if err != nil {
		return out, err
	}
	free, err := available(filepath.Join(root, "pools"))
	if err != nil {
		return out, err
	}
	entries, err := os.ReadDir(filepath.Join(root, "templates"))
	if err != nil {
		return out, err
	}
	networks := strings.Fields(nets)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return provider.Catalog{}, err
		}
		image, ok := strings.CutSuffix(entry.Name(), ".raw")
		if !ok || !imageName.MatchString(image) {
			continue
		}
		info, e := entry.Info()
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() < 1 || info.Size() > 65536<<30 {
			continue
		}
		size := (info.Size() + (1 << 30) - 1) >> 30
		for _, net := range networks {
			if !name.MatchString(net) || free < size {
				continue
			}
			if e := out.Add(provider.Placement{Node: node, Template: image, Bridge: net, DiskGiB: size, FreeGiB: free, MaxCPU: caps.VCPU.Max}); e != nil {
				return provider.Catalog{}, e
			}
		}
	}
	return out, nil
}
