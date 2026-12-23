package host

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestCacheNamespacesAndIdleBudget(t *testing.T) {
	ctx := t.Context()
	profile := Profile{Image: "fixture:1", CacheKind: "android", CacheVersion: "v1"}
	old := Assignment{ID: "older", Profile: "android", InstallationID: 10, Action: Prepare}
	running := Assignment{ID: "current", Profile: "android", InstallationID: 20, Action: Prepare}
	older, active := cacheKey(old, profile), cacheKey(running, profile)
	if older == active {
		t.Fatal("two installations share a writable cache")
	}
	if cacheKey(Assignment{Profile: "general", InstallationID: 10}, profile) == older {
		t.Fatal("two profiles share a writable cache")
	}
	updated := profile
	updated.CacheVersion = "v2"
	if cacheKey(old, updated) == older {
		t.Fatal("toolchain refresh reused the old cache namespace")
	}
	exec, err := openExecutor(ctx, filepath.Join(t.TempDir(), "tasks.db"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer exec.db.Close()
	for _, command := range []Assignment{old, running} {
		phase := Running
		if command.ID == old.ID {
			phase = Cleaned
		}
		if err := exec.set(ctx, Status{ID: command.ID, Profile: command.Profile, Phase: phase}); err != nil {
			t.Fatal(err)
		}
		if err := exec.trackCache(ctx, command, profile); err != nil {
			t.Fatal(err)
		}
	}
	caches := &cacheFixture{sizes: map[string]uint64{older: 40, active: 80}}
	// Combined budget is insufficient, so only the idle namespace may be removed.
	rules := &CacheRules{Host: CacheLimit{Bytes: 90}}
	count, err := exec.sweepCaches(ctx, caches, time.Now(), rules, func() bool { return false })
	if count != 1 || err != nil || !slices.Equal(caches.evicted, []string{older}) {
		t.Fatalf("unexpected cache eviction: %d %v %v", count, err, caches.evicted)
	}
	count, err = exec.sweepCaches(ctx, caches, time.Now(), rules, func() bool { return true })
	if count != 0 || err != nil {
		t.Fatalf("disk pressure evicted an active cache: %d %v", count, err)
	}
}

func TestLocalProfilesReserveDistinctSlots(t *testing.T) {
	ctx := t.Context()
	e, err := openExecutor(ctx, filepath.Join(t.TempDir(), "tasks.db"), nil, map[string]Profile{
		"general": {Image: "general", CPUs: 1, MemoryBytes: 100, MinFreeBytes: 50},
		"android": {Image: "android", CPUs: 2, MemoryBytes: 200, MinFreeBytes: 50},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.db.Close()
	e.parallel = 2
	res := Resources{CPUs: 3, TotalRAM: 512, FreeRAM: 400, Disks: []Disk{{Path: "/docker", FreeBytes: 100}}}
	for _, item := range []Assignment{
		{ID: "first", Profile: "general", Action: Prepare},
		{ID: "second", Profile: "android", Action: Prepare},
		{ID: "third", Profile: "android", Action: Prepare},
	} {
		if err := e.accept(ctx, item, res, "/docker"); err != nil {
			t.Fatal(err)
		}
	}
	statuses, err := e.statuses(ctx)
	if err != nil || len(statuses) != 3 || statuses[0].Phase != Prepared ||
		statuses[1].Phase != Prepared || statuses[2].Phase != Rejected {
		t.Fatalf("expected two different profiles to fit and one Android job to wait: %+v %v", statuses, err)
	}
}

type cacheFixture struct {
	sizes   map[string]uint64
	evicted []string
}

func (c *cacheFixture) cacheSize(_ context.Context, key string) (uint64, error) {
	return c.sizes[key], nil
}

func (c *cacheFixture) evictCache(_ context.Context, key string) error {
	c.evicted = append(c.evicted, key)
	return nil
}
