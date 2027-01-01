package scheduler

import (
	"errors"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/simulation"
)

func scaleFixture(t *testing.T) (*testFixture, pool.Clones, *simulation.Cluster) {
	f := newFixture(t)
	c, _, p := cloneFixture(f)
	cfg, _ := c.Catalog.Current("linux")
	cfg.MaxInstances = 4
	cfg.MaxCreating = 2
	cfg.IdleSeconds = 60
	cfg.Priority = 10
	cfg.Budget = pool.Budget{Instances: 4, Creating: 2, CPUs: 4, MemoryMiB: 4096, DiskGiB: 32, IPs: 4}
	c.Catalog["linux"][0] = cfg
	return f, c, p
}

func allowSimulation() error { return nil }

func TestScalingSharedBudget(t *testing.T) {
	for _, limit := range []string{"memory", "cpu", "disk", "ip", "instances"} {
		t.Run(limit, func(t *testing.T) {
			f, c, p := scaleFixture(t)
			cfg := c.Catalog["linux"][0]
			switch limit {
			case "memory":
				cfg.Budget.MemoryMiB = 2048
			case "cpu":
				cfg.Budget.CPUs = 2
			case "disk":
				cfg.Budget.DiskGiB = 16
			case "ip":
				cfg.Budget.IPs = 2
			case "instances":
				cfg.Budget.Instances = 2
			}
			c.Catalog["linux"][0] = cfg
			cfg.Priority = 0
			cfg.Label = "rr-other"
			cfg.Connection.ID = "alias"
			c.Catalog["other"] = []pool.Config{cfg}
			c.Providers[cfg.Connection] = p
			if err := c.Catalog.Validate(); err != nil {
				t.Fatal(err)
			}
			demand := map[string]int{"linux": 5, "other": 3}
			scale := func() []pool.Capacity {
				reports, err := c.ScaleSimulation(t.Context(), demand, allowSimulation)
				if err != nil {
					t.Fatal(err)
				}
				return reports
			}
			if r := scale(); r[0].Pool != "linux" || r[0].Started != 2 || r[0].Waiting != 3 || r[1].Started != 0 || r[0].Used.Creating != 2 {
				t.Fatal(r)
			}
			f.restart()
			c.DB = f.scheduler.db
			if r := scale(); r[0].Building != 2 || r[0].Started != 0 || r[1].Started != 0 {
				t.Fatal(r)
			}
			if err := c.Reconcile(t.Context()); err != nil {
				t.Fatal(err)
			}
			if r := scale(); r[0].Ready != 2 || r[0].Started != 0 || r[1].Waiting != 3 {
				t.Fatal(r)
			}
			f.now = f.now.Add(time.Hour)
			demand["linux"] = 1
			if r := scale(); r[0].Retired != 0 {
				t.Fatal(r)
			}
			f.now = f.now.Add(59 * time.Second)
			if r := scale(); r[0].Retired != 0 {
				t.Fatal(r)
			}
			f.restart()
			c.DB = f.scheduler.db
			f.now = f.now.Add(time.Second)
			if r := scale(); r[0].Retired != 1 || r[0].Used.Instances != 1 || r[1].Started != 1 {
				t.Fatal(r)
			}
			if creates, deletes := p.Calls(); creates != 3 || deletes != 1 {
				t.Fatal(creates, deletes)
			}
		})
	}
}

func TestScalingIsolationAndQuarantine(t *testing.T) {
	f, c, p := scaleFixture(t)
	cfg := c.Catalog["linux"][0]
	cfg.Label = "rr-other"
	cfg.Connection = provider.Connection{ID: "other", ClusterScope: "b"}
	cfg.MinReady = 1
	c.Catalog["other"] = []pool.Config{cfg}
	_, _, other := cloneFixture(f)
	c.Providers[cfg.Connection] = other
	p.SetIncomplete(true)
	demand := map[string]int{"linux": 5, "other": 0}
	r, err := c.ScaleSimulation(t.Context(), demand, allowSimulation)
	if !errors.Is(err, provider.ErrUnknown) || r[0].Started != 0 || r[1].Started != 1 {
		t.Fatal(r, err)
	}
	if err := c.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.SetIncomplete(false)
	inv, _ := other.Inventory(t.Context(), provider.Filter{})
	v := inv.Instances[0]
	v.Identity.Generation++
	other.Put(v)
	r, err = c.ScaleSimulation(t.Context(), demand, allowSimulation)
	if !errors.Is(err, provider.ErrConflict) || r[0].Started != 2 || r[1].Quarantined != 1 || r[1].Used.Instances != 1 {
		t.Fatal(r, err)
	}
	if _, deletes := other.Calls(); deletes != 0 {
		t.Fatal("deleted foreign VM")
	}
}

func TestScalingCoverageAndPause(t *testing.T) {
	f, c, p := scaleFixture(t)
	_, err := f.scheduler.db.Exec(`INSERT INTO reservations(id,host,generation,installation,organization,profile,phase,changed_at,actual_job) VALUES
 ('a','vm:a',1,1,'org','vm-linux','reserved',1,0),
 ('b','vm:b',1,1,'org','vm-linux','registered',1,12),
 ('c','vm:c',1,1,'org','vm-linux','draining',1,0)`)
	if err != nil {
		t.Fatal(err)
	}
	demand := map[string]int{"linux": 2}
	if _, err := c.ScaleSimulation(t.Context(), demand, func() error { return provider.ErrConflict }); !errors.Is(err, provider.ErrConflict) {
		t.Fatal(err)
	}
	if creates, _ := p.Calls(); creates != 0 {
		t.Fatal(creates)
	}
	r, err := c.ScaleSimulation(t.Context(), demand, allowSimulation)
	if err != nil || r[0].Demand != 1 || r[0].Started != 1 {
		t.Fatal(r, err)
	}
	if err := c.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	cfg := c.Catalog["linux"][0]
	cfg.Enabled = false
	cfg.Draining = true
	c.Catalog["linux"] = append(c.Catalog["linux"], cfg)
	r, err = c.ScaleSimulation(t.Context(), demand, allowSimulation)
	if err != nil || r[0].Retired != 1 || r[0].Started != 0 {
		t.Fatal(r, err)
	}
}
