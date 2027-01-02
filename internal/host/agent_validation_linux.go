package host

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func validateGuest(ctx context.Context, checks GuestChecks, dir string, local net.Addr) GuestValidation {
	var out GuestValidation
	if checks.RootFS {
		readGeometry(&out, dir)
	}
	if checks.Network {
		if tcp, ok := local.(*net.TCPAddr); ok {
			addr := tcp.AddrPort().Addr().Unmap()
			if link, ok := controllerLink(addr); ok {
				out.IP, out.MAC = addr.String(), link.HardwareAddr.String()
				if checks.DHCP {
					work, cancel := context.WithTimeout(ctx, 3*time.Second)
					cmd := exec.CommandContext(work, "/usr/bin/networkctl", "--json=short", "status", strconv.Itoa(link.Index))
					cmd.Env = []string{"LC_ALL=C", "SYSTEMD_PAGER=cat"}
					data, err := cmd.Output()
					cancel()
					out.DHCP = err == nil && networkdLease(data, link.Index, addr)
				}
			}
		}
	}
	if checks.GitHub {
		work, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		out.DNS, out.TLS = githubConnectivity(work, net.DefaultResolver.LookupNetIP, func(ctx context.Context, name string, addr netip.Addr) bool {
			d := tls.Dialer{Config: &tls.Config{ServerName: name, MinVersion: tls.VersionTLS12}}
			c, e := d.DialContext(ctx, "tcp", net.JoinHostPort(addr.String(), "443"))
			if e != nil {
				return false
			}
			c.Close()
			return true
		})
	}
	return out
}

// The separate boot unit records the measured ext4 geometry after resizing.
// A runner mount on a different filesystem must not inherit that result.
func readGeometry(out *GuestValidation, dir string) {
	var root, work unix.Stat_t
	if unix.Stat("/", &root) != nil || unix.Stat(dir, &work) != nil || root.Dev != work.Dev {
		return
	}
	f, err := os.Open("/run/runrs-root/geometry")
	if err != nil {
		return
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Sys().(*syscall.Stat_t).Uid != 0 || info.Size() > 160 {
		return
	}
	var stat unix.Statfs_t
	if unix.Statfs(dir, &stat) != nil || stat.Type != unix.EXT4_SUPER_MAGIC || stat.Bsize <= 0 {
		return
	}
	parseGeometry(out, f, root.Dev, stat.Blocks*uint64(stat.Bsize))
}

func parseGeometry(out *GuestValidation, f io.Reader, dev, visible uint64) {
	var major, minor uint32
	var disk, offset, part, fs uint64
	if n, e := fmt.Fscanf(f, "%d:%d %d %d %d %d", &major, &minor, &disk, &offset, &part, &fs); e != nil || n != 6 || major != unix.Major(dev) || minor != unix.Minor(dev) {
		return
	}
	if visible > fs || visible < fs-fs/5 {
		return
	}
	out.OffsetBytes = offset
	out.DiskBytes, out.PartitionBytes, out.FilesystemBytes = disk, part, fs
}

func controllerLink(ip netip.Addr) (net.Interface, bool) {
	if !ip.IsGlobalUnicast() {
		return net.Interface{}, false
	}
	links, err := net.Interfaces()
	if err != nil {
		return net.Interface{}, false
	}
	for _, link := range links {
		if link.Flags&net.FlagUp == 0 || link.Flags&net.FlagLoopback != 0 || len(link.HardwareAddr) != 6 {
			continue
		}
		addresses, err := link.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addresses {
			if addr, ok := a.(*net.IPNet); ok && addr.IP.Equal(net.IP(ip.AsSlice())) {
				return link, true
			}
		}
	}
	return net.Interface{}, false
}

func networkdLease(data []byte, index int, ip netip.Addr) bool {
	var link struct {
		Index     int
		Addresses []struct {
			Address      []byte
			ConfigSource string
		}
	}
	if json.Unmarshal(data, &link) != nil || link.Index != index {
		return false
	}
	for _, a := range link.Addresses {
		addr, ok := netip.AddrFromSlice(a.Address)
		if ok && addr == ip && (ip.Is4() && a.ConfigSource == "DHCPv4" || ip.Is6() && a.ConfigSource == "DHCPv6") {
			return true
		}
	}
	return false
}

// Only TLS handshakes, with no HTTP requests, redirects or credentials.
func githubConnectivity(ctx context.Context, lookup func(context.Context, string, string) ([]netip.Addr, error), dial func(context.Context, string, netip.Addr) bool) (bool, bool) {
	for _, name := range []string{"github.com", "api.github.com"} {
		addresses, err := lookup(ctx, "ip", name)
		if err != nil || len(addresses) == 0 {
			return false, false
		}
		connected := false
		for _, addr := range addresses {
			addr = addr.Unmap()
			if !addr.IsGlobalUnicast() || addr.IsPrivate() {
				continue
			}
			attempt, cancel := context.WithTimeout(ctx, 2*time.Second)
			connected = dial(attempt, name, addr)
			cancel()
			if connected {
				break
			}
		}
		if !connected {
			return true, false
		}
	}
	return true, true
}
