package main

import (
	"context"
	"database/sql"
	"net/url"
	"strconv"
	"time"

	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/pool"
)

type diagnosticView struct {
	Days, Revision, Page               int
	More, Unavailable, JobsUnavailable bool
	Entries                            []diagnosticEntry
}

type diagnosticEntry struct {
	Instance, ExternalID, Assignment, Pool, Provider                      string
	Generation, PoolRevision, Job                                         int64
	Started, Running, Stop, Ended, Changed                                int64
	Exit                                                                  *int
	Interrupted, Incomplete, Checked, Found, Partial, TimedOut, JobFailed bool
	Categories                                                            []string
}

func (d *diagnosticEntry) decode(flags host.GuestDiagnostics) {
	d.Checked = flags&host.DiagChecked != 0
	d.Found = flags&host.DiagFound != 0
	d.Partial = flags&host.DiagPartial != 0
	for _, c := range []struct {
		flag host.GuestDiagnostics
		name string
	}{
		{host.DiagLaunch, "launch"}, {host.DiagDisk, "disk"}, {host.DiagMemory, "memory"}, {host.DiagDNS, "dns"}, {host.DiagTLS, "tls"}, {host.DiagAccess, "access"}, {host.DiagTimeout, "timeout"}, {host.DiagConnection, "connection"}, {host.DiagOther, "other"},
	} {
		if flags&c.flag != 0 {
			d.Categories = append(d.Categories, c.name)
		}
	}
}

func (m *managedServer) diagnostics(ctx context.Context, q url.Values) *diagnosticView {
	a := m.active.Load()
	v := &diagnosticView{}
	if a == nil || a.clones == nil || a.clones.DB == nil {
		v.Unavailable = true
		return v
	}
	work, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := v.load(work, a.clones.DB, a.observer, m.config.Pools, q, time.Now()); err != nil {
		return &diagnosticView{Unavailable: true}
	}
	return v
}

func (v *diagnosticView) load(ctx context.Context, db *sql.DB, observer *github.Observer, catalog pool.Catalog, q url.Values, now time.Time) error {
	if err := db.QueryRowContext(ctx, "SELECT days,revision FROM vm_diagnostic_policy WHERE id=1").Scan(&v.Days, &v.Revision); err != nil {
		return err
	}
	page, err := strconv.Atoi(q.Get("page"))
	if err != nil || page < 1 || page > 200 {
		page = 1
	}
	v.Page = page
	match := q.Get("match")
	if len(match) > 128 {
		return nil
	}
	rows, err := db.QueryContext(ctx, `SELECT i.instance_id,i.external_id,i.placement_id,i.generation,i.pool_id,i.pool_revision,i.provider_id,
 r.id,r.installation,r.actual_repository,r.actual_job,d.started_at,coalesce(d.running_at,0),
 coalesce(d.stop_at,0),coalesce(d.ended_at,0),d.changed_at,d.exit_code,d.interrupted,d.flags,
 d.ended_at IS NULL AND (i.state!='running' OR r.phase='closed'),
 EXISTS(SELECT 1 FROM assignment_history WHERE assignment_id=r.id AND reason='Guest job time limit reached')
 FROM vm_diagnostics d JOIN vm_instances i USING(instance_id,generation)
 JOIN reservations r ON r.id=d.assignment_id AND r.host='vm:'||i.instance_id AND r.generation=i.generation
 WHERE d.changed_at>=?1 AND (?2='' OR i.pool_id=?2 OR i.instance_id=?2 OR i.external_id=?2 OR r.id=?2 OR (r.actual_job>0 AND CAST(r.actual_job AS TEXT)=?2))
 ORDER BY d.changed_at DESC,d.assignment_id LIMIT 51 OFFSET ?3`, now.Add(-time.Duration(v.Days)*24*time.Hour).UnixMilli(), match, (page-1)*50)
	if err != nil {
		return err
	}
	defer rows.Close()
	var keys []github.JobKey
	for rows.Next() {
		if len(v.Entries) == 50 {
			v.More = true
			break
		}
		var d diagnosticEntry
		var placement string
		var flags host.GuestDiagnostics
		var key github.JobKey
		if err = rows.Scan(&d.Instance, &d.ExternalID, &placement, &d.Generation, &d.Pool, &d.PoolRevision, &d.Provider,
			&d.Assignment, &key.Installation, &key.Repository, &key.ID, &d.Started, &d.Running, &d.Stop, &d.Ended, &d.Changed, &d.Exit, &d.Interrupted, &flags, &d.Incomplete, &d.TimedOut); err != nil {
			return err
		}
		if cfg, ok := catalog.Revision(d.Pool, d.PoolRevision); ok && cfg.ManagedVM() {
			d.Provider = cfg.Connection.ID
		}
		if placement != "" {
			d.Provider = placement
		}
		d.decode(flags)
		d.Job = key.ID
		keys = append(keys, key)
		v.Entries = append(v.Entries, d)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	if len(keys) > 0 && observer != nil {
		times, e := observer.JobTimings(ctx, keys)
		v.JobsUnavailable = e != nil
		for i, k := range keys {
			v.Entries[i].JobFailed = times[k].Failed
		}
	}
	return nil
}
