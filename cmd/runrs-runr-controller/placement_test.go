package main

import (
	"testing"

	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
)

func TestPlacementContention(t *testing.T) {
	config := func(scope, extra string) pool.Config {
		c := pool.Config{Kind: "proxmox", Automatic: true, Connection: provider.Connection{ID: scope, ClusterScope: scope}, VMID: 301, VMIDEnd: 302}
		if extra != "" {
			c.Alternatives = []pool.Placement{{Connection: provider.Connection{ID: extra, ClusterScope: extra}, VMID: 401, VMIDEnd: 402}}
		}
		return c
	}
	left, right := config("b", "a"), config("c", "b")
	independent := config("d", "")
	groups := placementScopes(pool.Catalog{"left": {left}, "right": {right}, "isolated": {independent}})
	if groups["c"] != "a" || groups["b"] != "a" || groups["a"] != "a" || groups["d"] != "d" {
		t.Fatal(groups)
	}
	if left.Overlaps(right) {
		t.Fatal("disjoint ranges")
	}
	right.Alternatives[0].VMID = 302
	if !left.Overlaps(right) || left.Overlaps(independent) {
		t.Fatal("wrong VMID overlap")
	}
	if _, ok := left.Target(""); ok {
		t.Fatal("ambiguous legacy target")
	}
	if target, ok := independent.Target(""); !ok || !target.Equal(independent) {
		t.Fatal("legacy target lost")
	}
}
