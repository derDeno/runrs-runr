package libvirt

import "testing"

func TestLinuxNodeLoad(t *testing.T) {
	a, e := ticks("cpu  100 0 0 100 0 0 0 0 20 0\ncpu0 0\ncpu1 0\n")
	if e != nil {
		t.Fatal(e)
	}
	b, e := ticks("cpu  110 0 10 170 10 0 0 0 25 0\ncpu0 0\ncpu1 0\n")
	if e != nil {
		t.Fatal(e)
	}
	mem := "MemTotal: 8192000 kB\nMemFree: 1 kB\nMemAvailable: 4096000 kB"
	l, e := linuxLoad(a, b, mem)
	if e != nil || l.CPUPercent != 20 || l.CPUs != 2 || l.TotalMiB != 8000 || l.FreeMiB != 4000 {
		t.Fatal(l, e)
	}
	if _, e = linuxLoad(b, a, mem); e == nil {
		t.Fatal("accepted counter reset")
	}
	if _, e = linuxLoad(a, b, "MemTotal: 102400 kB"); e == nil {
		t.Fatal("missing MemAvailable")
	}
	if _, e = ticks("cpu 1 2"); e == nil {
		t.Fatal("invalid counters")
	}
}
