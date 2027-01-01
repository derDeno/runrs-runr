package github

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/derDeno/runrs-runr/internal/control"
)

type workflowRun struct {
	ID      int64 `json:"id"`
	Attempt int   `json:"run_attempt"`
}

// RefreshPilot performs a final read for short-lived guests that may finish
// between two observer polls. It never uses the registration token.
func (o *Observer) RefreshPilot(ctx context.Context, id int64) error {
	for _, app := range o.settings.Apps {
		for _, installation := range app.Installations {
			if installation.ID == id {
				return o.syncInstallation(ctx, newAPI(app, installation, false))
			}
		}
	}
	return errors.New("unknown pilot installation")
}

func (o *Observer) syncLoop(ctx context.Context, client *api) {
	var consecutiveFailures int
	for ctx.Err() == nil {
		err := o.syncInstallation(ctx, client)
		if ctx.Err() != nil {
			return
		}
		delay := o.settings.interval
		if err != nil {
			o.log.Warn("GitHub reconciliation failed", "installation", client.installation.ID, "error", err)
			consecutiveFailures = min(consecutiveFailures+1, 7)
			delay = max(delay, time.Duration(1<<consecutiveFailures)*time.Second)
		} else {
			consecutiveFailures = 0
		}
		if !wait(ctx, max(delay, time.Until(client.blockedUntil))) {
			return
		}
	}
}

func (o *Observer) syncInstallation(ctx context.Context, client *api) error {
	policy, err := o.operator.Read(ctx)
	if err != nil {
		return err
	}
	if policy.Installation(client.installation.ID) == control.Disconnected {
		client.token = installationToken{}
		return nil
	}
	enabled := false
	var failures []error
	for _, repo := range client.installation.Repositories {
		if !policy.Observes(client.installation.ID, repo.ID) {
			continue
		}
		enabled = true
		if err := o.syncRepository(ctx, client, repo); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", repo.Name, err))
			if ctx.Err() != nil || time.Now().Before(client.blockedUntil) {
				break
			}
		}
	}
	if err := errors.Join(failures...); err != nil {
		return err
	}
	if !enabled {
		return nil
	}
	if err := o.store.synced(ctx, client.installation.ID, time.Now()); err != nil {
		return err
	}
	o.log.Info("GitHub reconciliation complete", "installation", client.installation.ID)
	return nil
}

func (o *Observer) syncRepository(ctx context.Context, client *api, repo Repository) error {
	installation := client.installation
	base := fmt.Sprintf("%s/repos/%s/%s", client.base, installation.Organization, repo.Name)

	// Scope is pinned by ID even if a repository name has changed hands.
	var current Repository
	if _, err := client.get(ctx, base, &current); err != nil {
		return err
	}
	if current.ID != repo.ID {
		return fmt.Errorf("configured repository ID does not match GitHub")
	}

	known, err := o.store.openJobs(ctx, installation.ID, repo.ID)
	if err != nil {
		return err
	}
	var failures []error
	observe := func(job githubJob) error {
		if item, ok := o.settings.observe(installation.ID, repo, job); ok {
			return o.store.observe(ctx, item)
		}
		return nil
	}
	for _, entry := range known {
		id := entry.id
		var job githubJob
		_, err := client.get(ctx, fmt.Sprintf("%s/actions/jobs/%d", base, id), &job)
		if err == nil && job.ID != id {
			err = fmt.Errorf("GitHub returned an unexpected job ID")
		}
		if err == nil {
			// A job can finish before GitHub assigns a runner. Keep its known
			// profile if the individual response has no labels.
			if len(job.Labels) == 0 && o.settings.Profiles[entry.profile] != "" {
				job.Labels = []string{o.settings.Profiles[entry.profile]}
			}
			err = observe(job)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("job %d: %w", id, err))
			if ctx.Err() != nil || time.Now().Before(client.blockedUntil) {
				return errors.Join(failures...)
			}
		}
	}

	seen := map[workflowRun]bool{}
	for _, status := range []string{"queued", "in_progress"} {
		endpoint := base + "/actions/runs?per_page=100&status=" + status
		err := list(ctx, client, endpoint, "workflow_runs", func(run workflowRun) error {
			if run.ID < 1 || run.Attempt < 1 {
				return fmt.Errorf("GitHub returned an invalid workflow run or attempt")
			}
			if seen[run] {
				return nil
			}
			seen[run] = true
			endpoint := fmt.Sprintf("%s/actions/runs/%d/attempts/%d/jobs?per_page=100", base, run.ID, run.Attempt)
			return list(ctx, client, endpoint, "jobs", func(job githubJob) error {
				job.RunID, job.RunAttempt = run.ID, run.Attempt
				return observe(job)
			})
		})
		if err != nil {
			failures = append(failures, err)
			if ctx.Err() != nil || time.Now().Before(client.blockedUntil) {
				break
			}
		}
	}
	return errors.Join(failures...)
}

func wait(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
