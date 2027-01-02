package main

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
)

var errMonitorLimits = errors.New("Check the monitoring thresholds.")

type monitorLimits struct{ Wait, Clone, Boot, JIT, Job, Cleanup, Pending, Errors int }

func defaultMonitorLimits() monitorLimits {
	return monitorLimits{Wait: 300, Clone: 600, Boot: 180, JIT: 30, Job: 3600, Cleanup: 300, Pending: 600, Errors: 3}
}

func (l monitorLimits) valid() bool {
	for _, v := range []int{l.Wait, l.Clone, l.Boot, l.JIT, l.Job, l.Cleanup, l.Pending} {
		if v < 0 || v > 604800 {
			return false
		}
	}
	return l.Errors >= 0 && l.Errors <= 10000
}

type monitorReport struct {
	Hours                        int
	At                           int64
	Unavailable, JobsUnavailable bool
	Total                        monitorGroup
	Pools, Providers             map[string]*monitorGroup
}
type distribution struct {
	Count             int
	Average, P95, Max int64
	Warning           bool
}
type monitorIssue struct {
	At                                         int64
	Provider, Pool, Instance, Assignment, Kind string
	Job                                        int64
}
type monitorGroup struct {
	CPUs, MemoryMiB, DiskGiB                                             int
	CapacityUnknown                                                      bool
	OldestInstance                                                       string
	Active, Pending, Unresolved, OperationErrors, ProbeErrors, JobErrors int
	OldestMS                                                             int64
	Warnings                                                             []string
	Recent                                                               []monitorIssue
	Durations                                                            map[string]distribution
	samples                                                              map[string][]int64
}

func (g *monitorGroup) duration(name string, start, end, since, now int64) {
	if start <= 0 || end < start || end < since || end > now {
		return
	}
	if g.samples == nil {
		g.samples = map[string][]int64{}
	}
	g.samples[name] = append(g.samples[name], end-start)
}

func (g *monitorGroup) finish(l monitorLimits) {
	g.Durations = map[string]distribution{}
	for _, metric := range []struct {
		name  string
		limit int
	}{{"Wait", l.Wait}, {"Clone", l.Clone}, {"Boot", l.Boot}, {"JIT", l.JIT}, {"Job", l.Job}, {"Cleanup", l.Cleanup}} {
		values := g.samples[metric.name]
		if len(values) == 0 {
			continue
		}
		slices.Sort(values)
		var sum int64
		for _, v := range values {
			sum += v
		}
		n := len(values)
		p95 := values[(95*n-1)/100]
		warn := metric.limit > 0 && p95 > int64(metric.limit)*1000
		g.Durations[metric.name] = distribution{Count: n, Average: sum / int64(n), P95: p95, Max: values[n-1], Warning: warn}
		if warn {
			g.Warnings = append(g.Warnings, metric.name)
		}
	}
	g.samples = nil
	if g.Unresolved > 0 {
		g.Warnings = append(g.Warnings, "Unresolved")
	}
	if l.Pending > 0 && g.OldestMS > int64(l.Pending)*1000 {
		g.Warnings = append(g.Warnings, "Pending")
	}
	if l.Errors > 0 && g.OperationErrors+g.ProbeErrors+g.JobErrors >= l.Errors {
		g.Warnings = append(g.Warnings, "Errors")
	}
}

func (g *monitorGroup) issue(i monitorIssue) {
	// Keep the most recent ten across all incident types.
	idx, _ := slices.BinarySearchFunc(g.Recent, i, func(a, b monitorIssue) int {
		return cmp.Compare(b.At, a.At)
	})
	if idx < 10 {
		g.Recent = slices.Insert(g.Recent, idx, i)
		if len(g.Recent) > 10 {
			g.Recent = g.Recent[:10]
		}
	}
}

type vmSample struct {
	resources provider.Resources
	monitorIssue
	revision                                                                            int64
	state                                                                               string
	pending, clone, cloned, boot, bound, cleanup, deleted, requested, registered, probe int64
	ops                                                                                 int
	opTime                                                                              int64
	key                                                                                 github.JobKey
}

func (g *monitorGroup) add(v vmSample, j github.JobTiming, since, now int64) {
	if v.state != "deleted" {
		g.Active++
		if v.resources.CPUs == 0 {
			g.CapacityUnknown = true
		}
		g.CPUs += v.resources.CPUs
		g.MemoryMiB += v.resources.MemoryMiB
		g.DiskGiB += v.resources.DiskGiB
	}
	if v.pending > 0 {
		g.Pending++
		if now-v.pending > g.OldestMS {
			g.OldestInstance = v.Instance
			g.OldestMS = now - v.pending
		}
	}
	if v.state == "quarantined" || v.state == "unknown" {
		g.Unresolved++
	}
	g.duration("Clone", v.clone, v.cloned, since, now)
	g.duration("Boot", v.boot, v.bound, since, now)
	g.duration("Cleanup", v.cleanup, v.deleted, since, now)
	g.duration("JIT", v.requested, v.registered, since, now)
	g.duration("Wait", j.Created, j.Started, since, now)
	g.duration("Job", j.Started, j.Completed, since, now)
	issue := v.monitorIssue
	if v.ops > 0 {
		g.OperationErrors += v.ops
		issue.At, issue.Kind = v.opTime, "Operation"
		g.issue(issue)
	}
	if v.probe >= since && v.probe > 0 && v.probe <= now {
		g.ProbeErrors++
		issue.At, issue.Kind = v.probe, "Probe"
		g.issue(issue)
	}
	if j.Failed && j.Completed >= since && j.Completed > 0 && j.Completed <= now {
		g.JobErrors++
		issue.At, issue.Kind = j.Completed, "Job"
		g.issue(issue)
	}
}

func (m *managedServer) monitor(ctx context.Context, hours string, l monitorLimits) *monitorReport {
	h := 24
	switch hours {
	case "1":
		h = 1
	case "168":
		h = 168
	}
	now := time.Now()
	r := &monitorReport{Hours: h, At: now.UnixMilli(), Pools: map[string]*monitorGroup{}, Providers: map[string]*monitorGroup{}}
	a := m.active.Load()
	if a == nil || a.clones == nil || a.clones.DB == nil {
		r.Unavailable = a == nil || len(m.config.Pools) > 0
		return r
	}
	work, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := r.collect(work, a.clones.DB, a.observer, m.config.Pools, l); err != nil {
		r.Unavailable = true
	}
	return r
}

func (r *monitorReport) collect(ctx context.Context, db *sql.DB, o *github.Observer, catalog pool.Catalog, l monitorLimits) error {
	since := r.At - int64(r.Hours)*3600000
	rows, err := db.QueryContext(ctx, monitorQuery, since, r.At)
	if err != nil {
		return err
	}
	defer rows.Close()
	var batch []vmSample
	var jobs []github.JobKey
	for rows.Next() {
		var v vmSample
		var plan []byte
		var placement string
		if err = rows.Scan(&plan, &placement, &v.Instance, &v.Pool, &v.Provider, &v.revision, &v.state,
			&v.bound, &v.probe, &v.pending, &v.clone, &v.cloned, &v.boot, &v.cleanup, &v.deleted,
			&v.ops, &v.opTime, &v.Assignment, &v.key.Installation, &v.key.Repository, &v.key.ID,
			&v.requested, &v.registered); err != nil {
			return err
		}
		if cfg, ok := catalog.Revision(v.Pool, v.revision); ok {
			if cfg.ManagedVM() {
				v.Provider = cfg.Connection.ID
			} else if cfg.Kind == "simulation" {
				v.resources = cfg.Resources
			}
		}
		if placement != "" {
			v.Provider = placement
		}
		if len(plan) > 0 {
			v.resources, _ = pool.PlannedResources(plan)
		}
		if v.key.ID > 0 {
			jobs = append(jobs, v.key)
			v.Job = v.key.ID
		}
		batch = append(batch, v)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	var times map[github.JobKey]github.JobTiming
	if len(jobs) > 0 {
		if o != nil {
			times, err = o.JobTimings(ctx, jobs)
		}
		r.JobsUnavailable = o == nil || err != nil
	}
	for _, v := range batch {
		if r.Pools[v.Pool] == nil {
			r.Pools[v.Pool] = &monitorGroup{}
		}
		if r.Providers[v.Provider] == nil {
			r.Providers[v.Provider] = &monitorGroup{}
		}
		for _, g := range []*monitorGroup{&r.Total, r.Pools[v.Pool], r.Providers[v.Provider]} {
			g.add(v, times[v.key], since, r.At)
		}
	}
	r.Total.finish(l)
	for _, group := range []map[string]*monitorGroup{r.Pools, r.Providers} {
		for _, g := range group {
			g.finish(l)
		}
	}
	return nil
}

// Aggregate operations before joining reservations so retries and assignment
// history do not multiply counts. Include older live VMs even when idle.
const monitorQuery = `
WITH relevant AS (
 SELECT instance_id FROM vm_operations WHERE finished_at BETWEEN ?1 AND ?2
 UNION SELECT instance_id FROM vm_instances WHERE state!='deleted'
), ops AS (
 SELECT o.instance_id,o.generation,
 min(CASE WHEN result IS NULL THEN started_at END) pending,
 min(CASE WHEN action IN ('clone','pilot-clone') AND result='verified' THEN started_at END) clone,
 max(CASE WHEN action IN ('clone','pilot-clone') AND result='verified' THEN finished_at END) cloned,
 min(CASE WHEN action='pilot-start' AND result='verified' THEN started_at END) boot,
 min(CASE WHEN action IN ('pilot-stop','pilot-force-stop','pilot-delete') THEN started_at END) cleanup,
 max(CASE WHEN action='pilot-delete' AND result='verified' THEN finished_at END) deleted,
 count(*) FILTER(WHERE result IN ('failed','quarantined') AND finished_at BETWEEN ?1 AND ?2) failures,
 max(CASE WHEN result IN ('failed','quarantined') AND finished_at BETWEEN ?1 AND ?2 THEN finished_at END) failure_at
 FROM relevant v JOIN vm_operations o ON o.instance_id=v.instance_id GROUP BY o.instance_id,o.generation
)
SELECT CASE WHEN i.state!='deleted' THEN (SELECT clone_plan FROM vm_operations WHERE instance_id=i.instance_id AND generation=i.generation AND action='pilot-clone' LIMIT 1) END,
i.placement_id,i.instance_id,i.pool_id,i.provider_id,i.pool_revision,i.state,coalesce(i.guest_bound_at,0),
 CASE WHEN i.template_result NOT IN ('','Passed') THEN coalesce(i.template_checked_at,0) ELSE 0 END,
 coalesce(pending,0),coalesce(clone,0),coalesce(cloned,0),coalesce(boot,0),coalesce(cleanup,0),coalesce(deleted,0),failures,coalesce(failure_at,0),
 coalesce(r.id,''),coalesce(r.installation,0),coalesce(r.actual_repository,0),coalesce(r.actual_job,0),
 coalesce((SELECT min(at) FROM assignment_history WHERE assignment_id=r.id AND phase='requesting'),0),
 coalesce((SELECT min(at) FROM assignment_history WHERE assignment_id=r.id AND phase='registered'),0)
FROM ops JOIN vm_instances i USING(instance_id,generation)
LEFT JOIN reservations r ON r.id=(SELECT id FROM reservations WHERE host='vm:'||i.instance_id AND generation=i.generation ORDER BY changed_at DESC,id DESC LIMIT 1)
ORDER BY i.instance_id`
