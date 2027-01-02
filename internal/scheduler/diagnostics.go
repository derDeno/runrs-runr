package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/derDeno/runrs-runr/internal/host"
)

type guestDiagnostic struct {
	start, running, stop, end int64
	flags                     host.GuestDiagnostics
	exit                      *int
	interrupted               bool
}

// Persist only state transitions and new categories, never each heartbeat.
// An unavailable diagnostics store must not prevent runner termination.
func (g *GuestPilot) saveDiagnostic(ctx context.Context, d guestDiagnostic) {
	if !g.sent || g.diagnostic == d || g.diagnostic.end != 0 {
		return
	}
	now := g.s.now().UnixMilli()
	if d.start == 0 {
		d.start = now
	}
	write, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	res, err := g.s.db.ExecContext(write, `INSERT INTO vm_diagnostics
(assignment_id,instance_id,generation,started_at,running_at,stop_at,ended_at,changed_at,flags,exit_code,interrupted)
SELECT r.id,i.instance_id,i.generation,?,nullif(?,0),nullif(?,0),nullif(?,0),?,?,?,?
FROM vm_instances i JOIN reservations r ON r.host='vm:'||i.instance_id AND r.generation=i.generation
WHERE i.instance_id=? AND i.generation=? AND i.consumed_at IS NOT NULL AND i.state='running' AND r.id=?
ON CONFLICT(assignment_id) DO UPDATE SET running_at=excluded.running_at,stop_at=excluded.stop_at,
ended_at=excluded.ended_at,changed_at=excluded.changed_at,flags=excluded.flags,
exit_code=excluded.exit_code,interrupted=excluded.interrupted
WHERE vm_diagnostics.instance_id=excluded.instance_id AND vm_diagnostics.generation=excluded.generation AND vm_diagnostics.ended_at IS NULL`,
		d.start, d.running, d.stop, d.end, now, d.flags, d.exit, d.interrupted, g.binding.InstanceID, g.binding.Generation, g.id)
	if err == nil {
		if n, e := res.RowsAffected(); e == nil && n == 1 {
			g.diagnostic = d
			return
		}
	}
	if !g.diagnosticWarning {
		g.diagnosticWarning = true
		g.s.log.Warn("guest diagnostics write incomplete", "instance", g.binding.InstanceID, "assignment_id", g.id)
	}
}

func (g *GuestPilot) observeDiagnostic(ctx context.Context, p host.GuestReport) {
	if !g.sent || g.diagnostic.end != 0 {
		return
	}
	d := g.diagnostic
	d.flags |= p.Diagnostics
	if p.Phase == host.Running && d.running == 0 {
		d.running = g.s.now().UnixMilli()
	}
	if p.Phase == host.Exited {
		d.end = g.s.now().UnixMilli()
		d.exit = &p.ExitCode
	}
	g.saveDiagnostic(ctx, d)
}

func (g *GuestPilot) EndDiagnostics(ctx context.Context) {
	if !g.sent || g.diagnostic.end != 0 {
		return
	}
	d := g.diagnostic
	d.end = g.s.now().UnixMilli()
	d.interrupted = true
	g.saveDiagnostic(ctx, d)
}

const pruneDiagnostics = `DELETE FROM vm_diagnostics WHERE changed_at < ?-(SELECT days*86400000 FROM vm_diagnostic_policy WHERE id=1)`

func PruneDiagnostics(ctx context.Context, db *sql.DB, now time.Time) error {
	_, err := db.ExecContext(ctx, pruneDiagnostics, now.UnixMilli())
	return err
}

var ErrDiagnosticPolicy = errors.New("Check the retention period and reload the diagnostic settings.")

func SetDiagnosticDays(ctx context.Context, db *sql.DB, days, revision int, now time.Time) error {
	if days < 1 || days > 90 {
		return ErrDiagnosticPolicy
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Increasing the period must not bring back already expired entries
	// between two scheduled cleanup runs.
	if _, err = tx.ExecContext(ctx, pruneDiagnostics, now.UnixMilli()); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, "UPDATE vm_diagnostic_policy SET days=?,revision=revision+1 WHERE id=1 AND revision=?", days, revision)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return ErrDiagnosticPolicy
	}
	if _, err = tx.ExecContext(ctx, pruneDiagnostics, now.UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}
