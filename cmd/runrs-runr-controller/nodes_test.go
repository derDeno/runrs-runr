package main

import (
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
)

func TestPlacementPressure(t *testing.T) {
	r := provider.Resources{CPUs: 2, MemoryMiB: 4096}
	cool := nodeState{Fresh: true, Load: provider.NodeLoad{CPUs: 16, CPUPercent: 15, TotalMiB: 32768, FreeMiB: 16384}, limits: nodeLimits{CPUPercent: 95, ReserveMiB: 1024}}
	hot := cool
	hot.Load.CPUPercent = 78
	a, b := placementCandidate{nodeLoad: 2}, placementCandidate{}
	a.worker.item.Resources = r
	b.worker.item.Resources = r
	a.worker.capacity = cool
	b.worker.capacity = hot
	if !a.prefer(&b) {
		t.Fatal("ignored external load")
	}
	a.planned = 2
	if !b.prefer(&a) {
		t.Fatal("ignored batch reservations")
	}
	if cool.slots(r, 7) != 3 {
		t.Fatal("failed to reserve memory")
	}
	cool.PendingMiB = 8192
	if cool.slots(r, 7) != 1 {
		t.Fatal("ignored cold bookings")
	}
	cool.Load.CPUPercent = 95
	if cool.slots(r, 7) != 0 {
		t.Fatal("ignored CPU threshold")
	}
	cool.Fresh = false
	if cool.slots(r, 7) != 7 {
		t.Fatal("no fallback")
	}
	cool.limits.RequireFresh = true
	if cool.allows(1) {
		t.Fatal("ignored missing measurements")
	}
}

func TestNodeSampleValidity(t *testing.T) {
	p := vmProvider{vmDetails: vmDetails{Name: "local", Kind: "libvirt", Node: "a", Scope: localScope, Checked: true, Revision: 3}}
	alias := p
	alias.Node = "alias"
	if alias.nodeKey() != p.nodeKey() {
		t.Fatal("KVM alias can bypass maintenance")
	}
	m := managedServer{config: managedConfig{Providers: map[string]vmProvider{"local": p}}, samples: map[string]nodeSample{}}
	s := nodeSample{Load: provider.NodeLoad{CPUs: 8, TotalMiB: 8192, FreeMiB: 5120}, At: time.Now(), Source: p.Name, Revision: p.Revision}
	m.samples[p.nodeKey()] = s
	if !m.nodeState(alias).Fresh {
		t.Fatal("missing measurements")
	}
	s.At = s.At.Add(-nodeTTL)
	m.samples[p.nodeKey()] = s
	if m.nodeState(p).Fresh {
		t.Fatal("accepted expired measurements")
	}
	s.At = time.Now()
	s.Revision--
	m.samples[p.nodeKey()] = s
	if m.nodeState(p).Fresh {
		t.Fatal("accepted wrong revision")
	}
}
