package libvirt

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
)

type cpuTicks struct {
	total, idle uint64
	cpus        int
}

func ticks(raw string) (cpuTicks, error) {
	var t cpuTicks
	lines := strings.Split(raw, "\n")
	f := strings.Fields(lines[0])
	if len(f) < 9 || f[0] != "cpu" {
		return t, provider.ErrUnknown
	}
	// Guest time is already part of user/nice. Idle includes iowait.
	for i, s := range f[1:9] {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil || n > ^uint64(0)-t.total {
			return cpuTicks{}, provider.ErrUnknown
		}
		t.total += n
		if i == 3 || i == 4 {
			t.idle += n
		}
	}
	for _, line := range lines[1:] {
		if !strings.HasPrefix(line, "cpu") {
			break
		}
		t.cpus++
	}
	return t, nil
}

func linuxLoad(a, b cpuTicks, mem string) (provider.NodeLoad, error) {
	if b.cpus != a.cpus || b.total <= a.total || b.idle < a.idle || b.idle-a.idle > b.total-a.total {
		return provider.NodeLoad{}, provider.ErrUnknown
	}
	l := provider.NodeLoad{CPUs: b.cpus, CPUPercent: 100 * float64((b.total-a.total)-(b.idle-a.idle)) / float64(b.total-a.total), FreeMiB: -1}
	for _, line := range strings.Split(mem, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[2] != "kB" || f[0] != "MemAvailable:" && f[0] != "MemTotal:" {
			continue
		}
		n, err := strconv.ParseUint(f[1], 10, 52)
		if err != nil {
			return provider.NodeLoad{}, provider.ErrUnknown
		}
		if f[0] == "MemTotal:" {
			l.TotalMiB = int(n >> 10)
		} else {
			l.FreeMiB = int(n >> 10)
		}
	}
	if !l.Valid() {
		return provider.NodeLoad{}, provider.ErrUnknown
	}
	return l, nil
}

func NodeLoad(ctx context.Context) (provider.NodeLoad, error) {
	read := func() (cpuTicks, error) {
		data, err := os.ReadFile("/proc/stat")
		if err != nil {
			return cpuTicks{}, err
		}
		return ticks(string(data))
	}
	a, err := read()
	if err != nil {
		return provider.NodeLoad{}, err
	}
	select {
	case <-ctx.Done():
		return provider.NodeLoad{}, ctx.Err()
	case <-time.After(250 * time.Millisecond):
	}
	b, err := read()
	if err != nil {
		return provider.NodeLoad{}, err
	}
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return provider.NodeLoad{}, err
	}
	return linuxLoad(a, b, string(mem))
}
