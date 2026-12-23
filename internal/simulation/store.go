package simulation

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"time"

	"github.com/derDeno/runner-runner/internal/sqlite"
)

//go:embed migrations/001_initial.sql
var initialSchema string

var (
	ErrUnknownAssignment = errors.New("unknown assignment")
	ErrInvalidTransition = errors.New("invalid phase transition")
)

type Store struct {
	db *sql.DB
}

func Open(ctx context.Context, path string) (*Store, error) {
	db, err := sqlite.Open(ctx, path, initialSchema)
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) Ready(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

func (s *Store) Import(ctx context.Context, source JobSource) error {
	jobs, err := source.Jobs(ctx)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, job := range jobs {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO jobs (installation_id, repository_id, job_id, organization, profile, queued_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (installation_id, repository_id, job_id) DO NOTHING`,
			job.InstallationID, job.RepositoryID, job.JobID, job.Organization, job.Profile, job.QueuedAt.UnixMilli())
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Claim returns the work already held by the agent, or reserves the slot for the oldest eligible job.
func (s *Store) Claim(ctx context.Context) (*Assignment, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	var assignment Assignment
	var queuedAt int64
	err = tx.QueryRowContext(ctx, `
		SELECT a.id, a.phase, j.installation_id, j.repository_id, j.job_id, j.organization, j.profile, j.queued_at
		FROM assignments a JOIN jobs j ON j.id = a.job_id
		WHERE a.phase != 'cleaned'`).Scan(&assignment.ID, &assignment.Phase, &assignment.Job.InstallationID,
		&assignment.Job.RepositoryID, &assignment.Job.JobID, &assignment.Job.Organization, &assignment.Job.Profile, &queuedAt)
	switch {
	case err == nil:
		assignment.Job.QueuedAt = time.UnixMilli(queuedAt).UTC()
		return &assignment, false, tx.Commit()
	case !errors.Is(err, sql.ErrNoRows):
		return nil, false, err
	}

	var jobRow int64
	err = tx.QueryRowContext(ctx, `
		SELECT id, installation_id, repository_id, job_id, organization, profile, queued_at
		FROM jobs WHERE profile = 'general' AND NOT EXISTS (
			SELECT 1 FROM assignments WHERE assignments.job_id = jobs.id
		)
		ORDER BY queued_at, id LIMIT 1`).Scan(&jobRow, &assignment.Job.InstallationID, &assignment.Job.RepositoryID,
		&assignment.Job.JobID, &assignment.Job.Organization, &assignment.Job.Profile, &queuedAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, false, tx.Commit()
	case err != nil:
		return nil, false, err
	}

	assignment.Phase = Reserved
	assignment.Job.QueuedAt = time.UnixMilli(queuedAt).UTC()
	err = tx.QueryRowContext(ctx, `
		INSERT INTO assignments (job_id, phase) VALUES (?, ?) RETURNING id`, jobRow, assignment.Phase).Scan(&assignment.ID)
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return &assignment, true, nil
}

func (s *Store) Report(ctx context.Context, id int64, next Phase) (bool, error) {
	order := map[Phase]int{Reserved: 0, Running: 1, Completed: 2, Cleaned: 3}
	rank, valid := order[next]
	if !valid || next == Reserved {
		return false, ErrInvalidTransition
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var current Phase
	err = tx.QueryRowContext(ctx, "SELECT phase FROM assignments WHERE id = ?", id).Scan(&current)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, ErrUnknownAssignment
	case err != nil:
		return false, err
	case rank <= order[current]:
		return false, tx.Commit() // A retry or late report cannot move an assignment backwards.
	case rank != order[current]+1:
		return false, ErrInvalidTransition
	}
	if _, err := tx.ExecContext(ctx, "UPDATE assignments SET phase = ? WHERE id = ?", next, id); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
