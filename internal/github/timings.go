package github

import (
	"context"
	"strings"
)

func positiveMS(ms int64) any {
	if ms <= 0 {
		return nil
	}
	return ms
}

// Keep the monitoring view independent of job names and repository metadata.
type JobTiming struct {
	Created, Started, Completed int64
	Failed                      bool
}

// JobTimings only reads the actual jobs recorded on VM reservations.
func (o *Observer) JobTimings(ctx context.Context, keys []JobKey) (map[JobKey]JobTiming, error) {
	out := make(map[JobKey]JobTiming)
	for len(keys) > 0 {
		n := min(len(keys), 100)
		args := make([]any, 0, n*3)
		for _, k := range keys[:n] {
			args = append(args, k.Installation, k.Repository, k.ID)
		}
		rows, err := o.store.db.QueryContext(ctx, `SELECT installation_id,repository_id,job_id,coalesce(created_ms,0),coalesce(started_ms,0),coalesce(completed_ms,0),
state=3 AND conclusion IN ('failure','timed_out','startup_failure','action_required')
FROM github_jobs WHERE (installation_id,repository_id,job_id) IN (VALUES `+strings.TrimSuffix(strings.Repeat("(?,?,?),", n), ",")+")", args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var k JobKey
			var t JobTiming
			if err = rows.Scan(&k.Installation, &k.Repository, &k.ID, &t.Created, &t.Started, &t.Completed, &t.Failed); err != nil {
				rows.Close()
				return nil, err
			}
			out[k] = t
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
		keys = keys[n:]
	}
	return out, nil
}
