package scheduler

import (
	"context"
	"crypto/rand"
	_ "embed"
	"fmt"
	"time"

	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
)

//go:embed reservations.sql
var schema string

//go:embed 002_fifo.sql
var fifoSchema string

//go:embed 003_history.sql
var historySchema string

//go:embed 004_host_profiles.sql
var hostProfilesSchema string

//go:embed 005_runner_slots.sql
var runnerSlotsSchema string

//go:embed 006_vm_clones.sql
var vmClonesSchema string

//go:embed 007_clone_plan.sql
var clonePlanSchema string

//go:embed 008_pilot_identity.sql
var pilotIdentitySchema string

//go:embed 009_vm_idle.sql
var vmIdleSchema string

//go:embed 010_guest_access.sql
var guestAccessSchema string

//go:embed 011_guest_cache.sql
var guestCacheSchema string

//go:embed 012_template_checks.sql
var templateSchema string

//go:embed 013_guest_network.sql
var guestNetworkSchema string

//go:embed 014_monitoring.sql
var monitoringSchema string

//go:embed 015_diagnostics.sql
var diagnosticSchema string

//go:embed 016_placement.sql
var placementSchema string

type phase string

const (
	reserved   phase = "reserved"
	requesting phase = "requesting"
	registered phase = "registered"
	canceling  phase = "canceling"
	uncertain  phase = "uncertain"
	draining   phase = "draining"
	closed     phase = "closed"
)

type reservation struct {
	id, host, organization, profile, reason string
	generation, installation                int64
	runner, actualJob, actualRepo           int64
	phase                                   phase
	changed                                 time.Time
}

func (s *Scheduler) reservations(ctx context.Context, history bool) ([]reservation, error) {
	condition := "WHERE phase != 'closed'"
	if history {
		condition = "WHERE phase != 'closed' OR id IN (SELECT id FROM reservations WHERE phase = 'closed' ORDER BY changed_at DESC LIMIT 20)"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, host, generation, installation, organization, profile,
		phase, changed_at, runner_id, actual_job, actual_repository, reason FROM reservations `+condition+` ORDER BY changed_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []reservation
	for rows.Next() {
		var r reservation
		var changed int64
		if err := rows.Scan(&r.id, &r.host, &r.generation, &r.installation, &r.organization, &r.profile,
			&r.phase, &changed, &r.runner, &r.actualJob, &r.actualRepo, &r.reason); err != nil {
			return nil, err
		}
		r.changed = time.UnixMilli(changed)
		result = append(result, r)
	}
	return result, rows.Err()
}

func (s *Scheduler) reserve(ctx context.Context, agent host.HostRecord, job github.Demand) error {
	return s.reserveDemand(ctx, agent, job, 0)
}

func (s *Scheduler) reserveDemand(ctx context.Context, agent host.HostRecord, job github.Demand, queued int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var occupied int
	if queued > 0 {
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM reservations WHERE profile=? AND installation=? AND phase NOT IN ('closed','canceling','draining') AND actual_job=0", job.Profile, job.Installation).Scan(&occupied); err != nil {
			return err
		}
		if occupied >= queued {
			return nil
		}
	}
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM reservations WHERE profile = ? AND phase != 'closed'", job.Profile).
		Scan(&occupied); err != nil {
		return err
	}
	if occupied >= maximum(s.config.Profiles[job.Profile].Parallel, s.policy.Profiles[job.Profile].Parallel) {
		return nil
	}
	var same int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE profile = ?)
		FROM reservations WHERE host = ? AND phase != 'closed'`, job.Profile, agent.Name).
		Scan(&occupied, &same); err != nil {
		return err
	}
	if occupied >= s.hostMaximum(agent, s.policy) || same >= s.profileMaximum(agent, job.Profile, s.policy) {
		return nil
	}
	var random [16]byte
	rand.Read(random[:])
	id := fmt.Sprintf("rr-%x", random)
	_, err = tx.ExecContext(ctx, `INSERT INTO reservations (id, host, generation, installation, organization, profile, phase, changed_at, reason)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, agent.Name, agent.Generation, job.Installation, job.Organization,
		job.Profile, reserved, s.now().UnixMilli(), "Awaiting host preparation")
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO assignment_history (assignment_id,at,phase,reason,runner_id,job_id)
		VALUES (?,?,?,?,0,0)`, id, s.now().UnixMilli(), reserved, "Awaiting host preparation"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.log.Info("pilot slot reserved", "assignment_id", id, "host", agent.Name, "organization", job.Organization)
	return nil
}

func (s *Scheduler) save(ctx context.Context, r reservation, next phase, reason string) error {
	changed := r.changed
	if next != r.phase {
		changed = s.now()
	}
	return s.saveAt(ctx, r, next, reason, changed)
}

func (s *Scheduler) saveAt(ctx context.Context, r reservation, next phase, reason string, changed time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var priorJob int64
	var priorReason string
	if err := tx.QueryRowContext(ctx, "SELECT actual_job, reason FROM reservations WHERE id=?", r.id).Scan(&priorJob, &priorReason); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE reservations SET phase = ?, reason = ?, changed_at = ?,
		runner_id = ?, actual_job = ?, actual_repository = ? WHERE id = ?`,
		next, reason, changed.UnixMilli(), r.runner, r.actualJob, r.actualRepo, r.id)
	if err != nil {
		return err
	}
	if next != r.phase || r.actualJob != priorJob || reason != priorReason {
		_, err = tx.ExecContext(ctx, `INSERT INTO assignment_history (assignment_id,at,phase,reason,runner_id,job_id)
			VALUES (?,?,?,?,?,?)`, r.id, s.now().UnixMilli(), next, reason, r.runner, r.actualJob)
		if err != nil {
			return err
		}
	}
	err = tx.Commit()
	if err == nil && (next != r.phase || next == closed) {
		s.log.Info("pilot assignment updated", "assignment_id", r.id, "phase", next, "runner_id", r.runner,
			"job_id", r.actualJob, "reason", reason)
	}
	return err
}

func (s *Scheduler) View(ctx context.Context) ([]github.AssignmentView, error) {
	items, err := s.reservations(ctx, true)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	policy, err := s.operator.Read(ctx)
	if err != nil {
		return nil, err
	}
	agents, err := s.hosts.List(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	runnerTimeout := policy.EffectiveRunnerTimeout()
	var result []github.AssignmentView
	for _, r := range items {
		item := github.AssignmentView{
			ID: r.id, Organization: r.organization, Profile: r.profile, Host: r.host, Phase: string(r.phase), Reason: r.reason,
			Updated: r.changed.UTC().Format("2006-01-02 15:04:05 UTC"), RunnerID: r.runner, JobID: r.actualJob,
			RepositoryID: r.actualRepo, InstallationID: r.installation,
		}
		agent := findHost(agents, r.host)
		if r.phase != closed && agent.Generation == r.generation && agent.Poll != nil {
			status := statusOf(agent, r.id)
			if status.ID != "" {
				item.RunnerLastSeen = agent.LastSeen
				item.RunnerPhase = status.Phase
			}
			if status.Phase == host.Running {
				item.RunnerOnline = agent.ReportFresh(now, runnerTimeout)
				item.RunnerOfflineSince = agent.OfflineSince(now, runnerTimeout)
			}
		}
		result = append(result, item)
	}
	return result, nil
}

func (s *Scheduler) HasReservations(ctx context.Context) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM reservations WHERE phase != 'closed')").Scan(&exists)
	return exists, err
}

func (s *Scheduler) Active(ctx context.Context, name string, installation int64) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM reservations WHERE phase != 'closed'
		AND ((? != '' AND host = ?) OR (? != 0 AND installation = ?)))`,
		name, name, installation, installation).Scan(&exists)
	return exists, err
}

func (s *Scheduler) History(ctx context.Context, assignment string) ([]github.AssignmentView, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.organization, r.host, r.profile, h.phase, h.reason, h.runner_id, h.job_id, h.at
		FROM assignment_history h JOIN reservations r ON r.id=h.assignment_id
		WHERE r.id=? ORDER BY h.event_id DESC LIMIT 200`, assignment)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []github.AssignmentView
	for rows.Next() {
		var item github.AssignmentView
		var stamp int64
		if err := rows.Scan(&item.ID, &item.Organization, &item.Host, &item.Profile, &item.Phase, &item.Reason, &item.RunnerID, &item.JobID, &stamp); err != nil {
			return nil, err
		}
		item.Updated = time.UnixMilli(stamp).UTC().Format(time.RFC3339)
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *Scheduler) Placement(ctx context.Context) (map[github.JobKey]github.Placement, error) {
	policy, err := s.operator.Read(ctx)
	if err != nil {
		return nil, err
	}
	queue, err := s.github.Queue(ctx)
	if err != nil {
		return nil, err
	}
	agents, err := s.hosts.List(ctx)
	if err != nil {
		return nil, err
	}
	reservations, err := s.reservations(ctx, false)
	if err != nil {
		return nil, err
	}
	result := make(map[github.JobKey]github.Placement, len(queue))
	for _, job := range queue {
		item := github.Placement{Reason: "No fresh host meets the profile and resource requirements"}
		free := false
		for _, agent := range agents {
			if agent.ReportFresh(s.now(), policy.HostTimeout()) && s.fits(agent, job.Profile, job.Installation, policy) {
				item.Hosts = append(item.Hosts, agent.Name)
				free = free || s.hostHasRoom(agent, job.Profile, reservations, "", policy)
			}
		}
		switch {
		case len(item.Hosts) != 0 && !free:
			item.Reason = "Eligible hosts are occupied"
		case len(item.Hosts) != 0 && profileCount(reservations, job.Profile) >= maximum(s.config.Profiles[job.Profile].Parallel, policy.Profiles[job.Profile].Parallel):
			item.Reason = "Profile parallel limit reached"
		case free:
			item.Reason = "Waiting for FIFO placement"
		}
		result[github.JobKey{Installation: job.Installation, Repository: job.Repository, ID: job.Job}] = item
	}
	return result, nil
}
