package github

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/webui"
)

// Keep the event store's numeric job state separate from its public label.
func (j dashboardJob) MarshalJSON() ([]byte, error) {
	type fields dashboardJob
	return json.Marshal(struct {
		fields
		State string
	}{fields(j), j.State.String()})
}

type dashboardJob struct {
	Organization, Repository, Name, Profile, Conclusion, URL string
	Attempt                                                  int
	State                                                    jobState
	RunnerID                                                 int64
	ID, RepositoryID                                         int64
	Host                                                     string
	InstallationID                                           int64
	Waiting                                                  Placement
	queuedAt                                                 int64
}

type dashboardSync struct {
	Organization string
	App          string
	Installation int64
	LastSuccess  string
}

type dashboard struct {
	webui.Page
	webui.Scheduling
	Queued, Running, Completed              int
	Status                                  string
	Jobs                                    []dashboardJob
	Sync                                    []dashboardSync
	Assignments                             []AssignmentView
	Organization, Repository, Host, Profile string
}

type AssignmentView struct {
	ID, Organization, Profile, Host, Phase, Reason, Updated string
	RunnerID, JobID, RepositoryID                           int64
	RunnerOnline                                            bool
	RunnerLastSeen, RunnerOfflineSince                      string        `json:",omitempty"`
	InstallationID                                          int64         `json:"-"`
	CurrentJob                                              *dashboardJob `json:",omitempty"`
	RunnerPhase                                             string        `json:",omitempty"`
	ReportOnly                                              bool          `json:",omitempty"`
}

type JobKey struct{ Installation, Repository, ID int64 }
type Placement struct {
	Reason string
	Hosts  []string
}

func (o *Observer) Ready(w http.ResponseWriter, r *http.Request) {
	if err := o.store.db.PingContext(r.Context()); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (o *Observer) Authenticate(username, password string) bool {
	actual, expected := sha256.Sum256([]byte(password)), sha256.Sum256([]byte(o.settings.password))
	return subtle.ConstantTimeCompare(actual[:], expected[:]) == 1 && username == "admin"
}

// Queue returns an authenticated dashboard snapshot, including the requested filters.
func (o *Observer) Queue(r *http.Request, ui webui.Page) (dashboard, error) {
	page, err := o.dashboard(r.Context())
	if err != nil {
		o.log.Error("read GitHub queue", "error", err)
		return dashboard{}, errors.New("queue unavailable")
	}
	query := r.URL.Query()
	page.Organization, page.Repository, page.Host, page.Profile = query.Get("organization"), query.Get("repository"), query.Get("host"), query.Get("profile")
	page.Page = ui
	if ui.Title == "Jobs" {
		page.Status = query.Get("status")
	}
	page.filter()
	for _, job := range page.Jobs {
		switch job.State {
		case queued:
			page.Queued++
		case inProgress:
			page.Running++
		case completed:
			page.Completed++
		}
	}
	if ui.Title == "Overview" && len(page.Jobs) > 6 {
		page.Jobs = page.Jobs[:6]
	}
	switch ui.Title {
	case "Runners":
		page.runnerOverview()
	case "Assignments":
		page.Jobs = nil
	default:
		page.Assignments = nil
	}
	return page, nil
}

func (a AssignmentView) matchesJob(job dashboardJob) bool {
	if a.InstallationID != job.InstallationID {
		return false
	}
	if a.JobID != 0 {
		return a.JobID == job.ID && a.RepositoryID == job.RepositoryID
	}
	// A webhook may arrive before the next scheduler tick records the job.
	return a.Phase != "closed" && job.State == inProgress && a.RunnerID != 0 && a.RunnerID == job.RunnerID
}

func (d *dashboard) runnerOverview() {
	d.Assignments = slices.DeleteFunc(d.Assignments, func(a AssignmentView) bool { return a.Phase == "closed" })
	for i := range d.Assignments {
		a := &d.Assignments[i]
		for _, job := range d.Jobs {
			if job.State == inProgress && a.matchesJob(job) && (job.RunnerID == 0 || a.RunnerID == job.RunnerID) {
				a.CurrentJob = &job
				break
			}
		}
	}
	d.Jobs = slices.DeleteFunc(d.Jobs, func(j dashboardJob) bool { return j.State != queued })
	slices.SortFunc(d.Jobs, func(a, b dashboardJob) int {
		return cmp.Or(cmp.Compare(a.queuedAt, b.queuedAt), cmp.Compare(a.ID, b.ID),
			cmp.Compare(a.RepositoryID, b.RepositoryID), cmp.Compare(a.InstallationID, b.InstallationID))
	})
}

func (d *dashboard) filter() {
	var jobs []dashboardJob
	for _, job := range d.Jobs {
		for _, assignment := range d.Assignments {
			if assignment.matchesJob(job) {
				job.Host = assignment.Host
				break
			}
		}
		if match(d.Organization, job.Organization) && match(d.Repository, job.Repository) &&
			(match(d.Host, job.Host) || slices.ContainsFunc(job.Waiting.Hosts, func(name string) bool { return match(d.Host, name) })) &&
			match(d.Profile, job.Profile) && match(d.Status, job.State.String()) {
			jobs = append(jobs, job)
		}
	}
	d.Jobs = jobs
	var assignments []AssignmentView
	for _, assignment := range d.Assignments {
		if !match(d.Organization, assignment.Organization) || !match(d.Host, assignment.Host) || !match(d.Profile, assignment.Profile) {
			continue
		}
		if d.Repository != "" {
			found := false
			for _, job := range d.Jobs {
				if assignment.matchesJob(job) {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		assignments = append(assignments, assignment)
	}
	d.Assignments = assignments
}

func match(filter, value string) bool {
	return filter == "" || strings.EqualFold(filter, value)
}

func (o *Observer) dashboard(ctx context.Context) (dashboard, error) {
	var page dashboard
	var history []dashboardJob
	for _, app := range o.settings.Apps {
		for _, installation := range app.Installations {
			var last int64
			err := o.store.db.QueryRowContext(ctx, `SELECT last_success FROM sync_status
				WHERE installation_id = ?`, installation.ID).Scan(&last)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return page, err
			}
			lastSuccess := "Pending"
			if last != 0 {
				lastSuccess = time.Unix(last, 0).UTC().Format("2006-01-02 15:04:05 UTC")
			}
			page.Sync = append(page.Sync, dashboardSync{
				Organization: installation.Organization, App: app.Name,
				Installation: installation.ID, LastSuccess: lastSuccess,
			})
			for _, repo := range installation.Repositories {
				jobs, err := o.store.dashboardJobs(ctx, installation, repo)
				if err != nil {
					return page, err
				}
				for _, job := range jobs {
					if job.State == completed {
						history = append(history, job)
					} else {
						page.Jobs = append(page.Jobs, job)
					}
				}
			}
		}
	}
	page.Jobs = append(page.Jobs, history...)
	if o.placementView != nil {
		placement, err := o.placementView(ctx)
		if err != nil {
			return page, err
		}
		policy, err := o.operator.Read(ctx)
		if err != nil {
			return page, err
		}
		page.Paused = policy.StartsPaused
		for i := range page.Jobs {
			job := &page.Jobs[i]
			if job.State != queued {
				continue
			}
			job.Waiting = placement[JobKey{job.InstallationID, job.RepositoryID, job.ID}]
			switch {
			case policy.StartsPaused:
				job.Waiting.Reason = "New starts are paused"
			case policy.Installation(job.InstallationID) == control.Paused:
				job.Waiting.Reason = "GitHub access for this organization is paused"
			case policy.Installation(job.InstallationID) == control.Disconnected:
				job.Waiting.Reason = "This organization is disconnected from the GitHub App"
			case !policy.Schedules(job.InstallationID, job.RepositoryID):
				job.Waiting.Reason = "This repository is excluded"
			case job.Waiting.Reason == "":
				job.Waiting.Reason = "Outside the pilot routing targets"
			}
		}
	}
	if o.assignmentView != nil {
		page.Pilot = true
		items, err := o.assignmentView(ctx)
		if err != nil {
			return page, err
		}
		page.Assignments = items
	}
	return page, nil
}

func (s jobStore) dashboardJobs(ctx context.Context, installation Installation, repo Repository) ([]dashboardJob, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT job_id, run_id, attempt, name, profile, state, conclusion, runner_id, queued_at
		FROM github_jobs WHERE installation_id = ? AND repository_id = ? AND state < 3
		UNION ALL SELECT * FROM (
			SELECT job_id, run_id, attempt, name, profile, state, conclusion, runner_id, queued_at
			FROM github_jobs WHERE installation_id = ? AND repository_id = ? AND state = 3
			ORDER BY job_id DESC LIMIT 50
		)`, installation.ID, repo.ID, installation.ID, repo.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []dashboardJob
	for rows.Next() {
		job := dashboardJob{Organization: installation.Organization, Repository: repo.Name, RepositoryID: repo.ID, InstallationID: installation.ID}
		var id, runID int64
		if err := rows.Scan(&id, &runID, &job.Attempt, &job.Name, &job.Profile, &job.State, &job.Conclusion, &job.RunnerID, &job.queuedAt); err != nil {
			return nil, err
		}
		job.URL = fmt.Sprintf("https://github.com/%s/%s/actions/runs/%d/job/%d", installation.Organization, repo.Name, runID, id)
		job.ID = id
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}
