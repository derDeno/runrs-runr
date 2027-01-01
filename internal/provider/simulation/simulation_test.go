package simulation

import (
	"errors"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
)

func TestLifecycleAndReusedTarget(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(100, 0)
	c := New(Config{Node: "n1", Storage: "local", ResourcePool: "pilot"}, func() time.Time { return now })
	ref := provider.InstanceRef{ExternalID: "101", Node: "n1"}
	create := provider.CreateRequest{
		RequestID: "clone", Identity: provider.Identity{OwnerID: "controller", InstanceID: "vm", Generation: 1},
		Spec: provider.Spec{Target: ref, TemplateRevision: "linux", Storage: "local", ResourcePool: "pilot"},
	}
	if _, err := c.Create(ctx, create); err != nil {
		t.Fatal(err)
	}
	request := func(id string) provider.InstanceRequest {
		t.Helper()
		vm, err := c.Inspect(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		return provider.InstanceRequest{RequestID: id, Instance: vm}
	}
	resources := provider.Resources{CPUs: 2, MemoryMiB: 4096, DiskGiB: 50, Network: "test"}
	if _, err := c.Configure(ctx, provider.ChangeRequest{InstanceRequest: request("configure"), Resources: resources}); err != nil {
		t.Fatal(err)
	}
	start := request("start")
	if start.Instance.Resources != resources {
		t.Fatal("resources not applied")
	}
	c.FailNext(nil, provider.ErrUnknown)
	if _, err := c.Start(ctx, start); !errors.Is(err, provider.ErrUnknown) {
		t.Fatal(err)
	}
	stop := request("stop")
	if !stop.Instance.Running {
		t.Fatal("lost start response should leave guest running")
	}
	if _, err := c.Stop(ctx, stop); err != nil {
		t.Fatal(err)
	}
	remove := request("delete")
	if _, err := c.Delete(ctx, remove); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	inv, err := c.Inventory(ctx, provider.Filter{})
	if err != nil || !inv.Complete || len(inv.Instances) != 0 || !inv.At.Equal(now) {
		t.Fatalf("inventory=%+v: %v", inv, err)
	}
	replacement := remove.Instance
	replacement.UUID = "replacement"
	c.Put(replacement)
	if _, err := c.Delete(ctx, remove); !errors.Is(err, provider.ErrConflict) {
		t.Fatal("accepted stale UUID")
	}
	if request("inspect").Instance != replacement {
		t.Fatal("replacement changed")
	}
}
