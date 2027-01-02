package github

import (
	"path/filepath"
	"testing"
	"time"
)

func TestJobTimings(t *testing.T) {
	ctx := t.Context()
	cfg := testSettings()
	path := filepath.Join(t.TempDir(), "jobs.db")
	o := openTestObserver(t, path, cfg)
	job := githubJob{ID: 33, RunID: 11, Status: "completed", Conclusion: "failure", Labels: []string{"rr-general"}, CreatedAt: time.Unix(100, 0), StartedAt: time.Unix(111, 0), CompletedAt: time.Unix(181, 0)}
	for _, state := range []string{"completed", "queued"} {
		job.Status = state
		observed, ok := cfg.observe(10, Repository{ID: 20}, job)
		if !ok {
			t.Fatal(state)
		}
		if err := o.store.observe(ctx, observed); err != nil {
			t.Fatal(err)
		}
		job.CreatedAt = time.Time{}
		job.StartedAt = time.Time{}
		job.CompletedAt = time.Time{}
	}
	job.ID = 34
	missing, _ := cfg.observe(10, Repository{ID: 20}, job)
	if err := o.store.observe(ctx, missing); err != nil {
		t.Fatal(err)
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	o = openTestObserver(t, path, cfg)
	keys := make([]JobKey, 101)
	for i := range keys {
		keys[i] = JobKey{Installation: 10, Repository: 20, ID: int64(i + 33)}
	}
	keys[0], keys[100] = keys[100], keys[0]
	result, err := o.JobTimings(ctx, keys)
	if err != nil || len(result) != 2 || result[keys[100]] != (JobTiming{Created: 100000, Started: 111000, Completed: 181000, Failed: true}) || result[keys[1]] != (JobTiming{}) {
		t.Fatal(result, err)
	}
}
