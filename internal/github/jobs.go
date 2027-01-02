package github

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type jobState int

const (
	queued jobState = iota + 1
	inProgress
	completed
)

func (s jobState) String() string {
	switch s {
	case queued:
		return "Queued"
	case inProgress:
		return "In progress"
	case completed:
		return "Completed"
	default:
		return "Unknown"
	}
}

type githubJob struct {
	ID          int64     `json:"id"`
	RunID       int64     `json:"run_id"`
	RunAttempt  int       `json:"run_attempt"`
	Name        string    `json:"name"`
	Labels      []string  `json:"labels"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion"`
	RunnerID    int64     `json:"runner_id"`
	CreatedAt   time.Time `json:"created_at"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
}

type observation struct {
	CreatedMS, StartedMS, CompletedMS int64
	InstallationID                    int64
	RepositoryID                      int64
	JobID                             int64
	RunID                             int64
	Attempt                           int
	Name                              string
	Profile                           string
	State                             jobState
	Conclusion                        string
	RunnerID                          int64
	QueuedAt                          int64
	PilotTarget                       bool
}

func (s Settings) observe(installation int64, repo Repository, job githubJob) (observation, bool) {
	var state jobState
	switch job.Status {
	case "queued":
		state = queued
	case "in_progress":
		state = inProgress
	case "completed":
		state = completed
	default:
		return observation{}, false
	}
	if job.ID <= 0 || job.RunID <= 0 || job.RunAttempt < 0 {
		return observation{}, false
	}
	var profile string
	for name, label := range s.Profiles {
		for _, actual := range job.Labels {
			if strings.EqualFold(label, actual) {
				if profile != "" && profile != name {
					return observation{}, false
				}
				profile = name
			}
		}
	}
	if profile == "" {
		return observation{}, false
	}
	queuedAt := job.CreatedAt.UnixMilli()
	if job.CreatedAt.IsZero() {
		queuedAt = time.Now().UnixMilli()
	}
	var started, completedAt int64
	if state >= inProgress {
		started = job.StartedAt.UnixMilli()
	}
	if state == completed {
		completedAt = job.CompletedAt.UnixMilli()
	}
	return observation{
		CreatedMS: job.CreatedAt.UnixMilli(), StartedMS: started, CompletedMS: completedAt,
		InstallationID: installation, RepositoryID: repo.ID, JobID: job.ID, RunID: job.RunID, Attempt: job.RunAttempt,
		Name: job.Name, Profile: profile, State: state, Conclusion: job.Conclusion, RunnerID: job.RunnerID,
		QueuedAt: queuedAt, PilotTarget: len(job.Labels) == 1 && strings.HasPrefix(strings.ToLower(s.Profiles[profile]), "rr-"),
	}, true
}

//go:embed migrations/001_observer.sql
var schema string

//go:embed migrations/002_pilot.sql
var pilotSchema string

//go:embed migrations/003_job_times.sql
var jobTimeSchema string

type jobStore struct{ db *sql.DB }

func (s jobStore) receive(ctx context.Context, app, delivery string, job observation) error {
	data, err := json.Marshal(job)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO deliveries (app, delivery, observation) VALUES (?, ?, ?)
		ON CONFLICT (app, delivery) DO NOTHING`, app, delivery, data)
	return err
}

func (s jobStore) processNext(ctx context.Context, settings Settings) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var id int64
	var app string
	var data []byte
	err = tx.QueryRowContext(ctx, `SELECT id, app, observation FROM deliveries
		WHERE observation IS NOT NULL ORDER BY id LIMIT 1`).Scan(&id, &app, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var job observation
	if err := json.Unmarshal(data, &job); err != nil {
		return false, err
	}
	if _, ok := settings.authorize(app, job.InstallationID, job.RepositoryID); ok {
		if err := merge(ctx, tx, job); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE deliveries SET observation = NULL WHERE id = ?", id); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s jobStore) observe(ctx context.Context, job observation) error {
	return merge(ctx, s.db, job)
}

type statementExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func merge(ctx context.Context, executor statementExecutor, job observation) error {
	_, err := executor.ExecContext(ctx, `
		INSERT INTO github_jobs (installation_id, repository_id, job_id, run_id, attempt, name, profile, state, conclusion, runner_id, queued_at, pilot_target,
			created_ms, started_ms, completed_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (installation_id, repository_id, job_id) DO UPDATE SET
			state = MAX(github_jobs.state, excluded.state),
			created_ms = coalesce(github_jobs.created_ms, excluded.created_ms),
			started_ms = coalesce(github_jobs.started_ms, excluded.started_ms),
			completed_ms = coalesce(github_jobs.completed_ms, excluded.completed_ms),
			attempt = CASE WHEN github_jobs.attempt = 0 THEN excluded.attempt ELSE github_jobs.attempt END,
			runner_id = CASE WHEN excluded.state >= github_jobs.state AND excluded.runner_id > 0
				THEN excluded.runner_id ELSE github_jobs.runner_id END,
			queued_at = CASE WHEN github_jobs.queued_at = 0 THEN excluded.queued_at ELSE github_jobs.queued_at END,
			pilot_target = CASE WHEN excluded.state = 1 AND github_jobs.state = 1
				THEN excluded.pilot_target ELSE github_jobs.pilot_target END,
			conclusion = CASE WHEN excluded.state = 3 AND github_jobs.conclusion = ''
				THEN excluded.conclusion ELSE github_jobs.conclusion END`,
		job.InstallationID, job.RepositoryID, job.JobID, job.RunID, job.Attempt, job.Name, job.Profile, job.State, job.Conclusion,
		job.RunnerID, job.QueuedAt, job.PilotTarget, positiveMS(job.CreatedMS), positiveMS(job.StartedMS), positiveMS(job.CompletedMS))
	return err
}

type knownJob struct {
	id      int64
	profile string
}

func (s jobStore) openJobs(ctx context.Context, installation, repo int64) ([]knownJob, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT job_id, profile FROM github_jobs
		WHERE installation_id = ? AND repository_id = ? AND state < 3 ORDER BY job_id`, installation, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []knownJob
	for rows.Next() {
		var job knownJob
		if err := rows.Scan(&job.id, &job.profile); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (s jobStore) synced(ctx context.Context, installation int64, when time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sync_status (installation_id, last_success) VALUES (?, ?)
		ON CONFLICT (installation_id) DO UPDATE SET last_success = excluded.last_success`, installation, when.Unix())
	return err
}
