package host

import (
	"context"
	"golang.org/x/sys/unix"
	"net/netip"
	"strings"
	"testing"
)

func TestGuestValidationGeometry(t *testing.T) {
	const geometry = "8:1 4294967296 1048576 4293918720 4293918720\n"
	for _, tc := range []struct {
		dev, visible uint64
		ok           bool
	}{
		{unix.Mkdev(8, 1), 3900000000, true}, {unix.Mkdev(8, 2), 3900000000, false}, {unix.Mkdev(8, 1), 1 << 30, false}, {unix.Mkdev(8, 1), 5 << 30, false},
	} {
		var out GuestValidation
		parseGeometry(&out, strings.NewReader(geometry), tc.dev, tc.visible)
		if (out.DiskBytes == 4<<30 && out.OffsetBytes == 1<<20 && out.FilesystemBytes == 4293918720) != tc.ok {
			t.Fatal(tc, out)
		}
	}
}

func TestNetworkdLease(t *testing.T) {
	const data = `{"Index":3,"Addresses":[{"Address":[10,20,0,2],"ConfigSource":"DHCPv4"}]}`
	ip := netip.MustParseAddr("10.20.0.2")
	if !networkdLease([]byte(data), 3, ip) || networkdLease([]byte(data), 2, ip) || networkdLease([]byte(data), 3, ip.Next()) || networkdLease([]byte(strings.Replace(data, "DHCPv4", "static", 1)), 3, ip) || networkdLease(nil, 3, ip) {
		t.Fatal("lease must match address and link")
	}
}

func TestGitHubConnectivity(t *testing.T) {
	for _, mode := range []string{"ok", "private", "dns", "tls"} {
		calls := 0
		dns, tls := githubConnectivity(t.Context(), func(_ context.Context, network, name string) ([]netip.Addr, error) {
			if network != "ip" || name != "github.com" && name != "api.github.com" {
				t.Fatal(network, name)
			}
			if mode == "dns" {
				return nil, context.DeadlineExceeded
			}
			addresses := []netip.Addr{netip.MustParseAddr("::1"), netip.MustParseAddr("10.0.0.1")}
			if mode != "private" {
				addresses = append(addresses, netip.MustParseAddr("192.0.2.1"))
			}
			return addresses, nil
		}, func(_ context.Context, name string, ip netip.Addr) bool {
			if ip.String() != "192.0.2.1" {
				t.Fatal(ip)
			}
			calls++
			return name != "api.github.com" || mode != "tls"
		})
		if dns != (mode != "dns") || tls != (mode == "ok") || tls && calls != 2 {
			t.Fatal(mode, dns, tls, calls)
		}
	}
}
