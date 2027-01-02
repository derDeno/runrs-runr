// Package control stores operator choices independently of ephemeral sessions.
package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/derDeno/runrs-runr/internal/sqlite"
)

const schema = `
CREATE TABLE operator_settings (id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL, data TEXT NOT NULL);
INSERT INTO operator_settings VALUES(1, 0, '{}');
CREATE TABLE audit (id INTEGER PRIMARY KEY, actor TEXT NOT NULL, action TEXT NOT NULL, target TEXT NOT NULL,
    detail TEXT NOT NULL, at INTEGER NOT NULL);
`

const (
	Active       = "active"
	Paused       = "paused"
	Disconnected = "disconnected"
)

type Limits struct {
	Parallel    *int   `json:"parallel,omitempty"`
	ReserveCPU  int    `json:"reserve_cpu,omitempty"`
	ReserveRAM  uint64 `json:"reserve_ram,omitempty"`
	ReserveDisk uint64 `json:"reserve_disk,omitempty"`
	CacheBytes  uint64 `json:"cache_bytes,omitempty"`
	CacheHours  int    `json:"cache_hours,omitempty"`
}

const DefaultReportTimeout = 15 * time.Second

type Settings struct {
	ProviderRestoreLock bool                         `json:"provider_restore_lock,omitempty"`
	HostSeconds         int                          `json:"host_timeout_seconds,omitempty"`
	RunnerSeconds       int                          `json:"runner_timeout_seconds,omitempty"`
	StartsPaused        bool                         `json:"starts_paused,omitempty"`
	Installations       map[int64]string             `json:"installations,omitempty"`
	PilotEnabled        map[int64]bool               `json:"pilot_enabled,omitempty"`
	ExcludedRepos       map[string]bool              `json:"excluded_repos,omitempty"`
	DrainingHosts       map[string]bool              `json:"draining_hosts,omitempty"`
	Hosts               map[string]Limits            `json:"hosts,omitempty"`
	Profiles            map[string]Limits            `json:"profiles,omitempty"`
	HostProfiles        map[string]map[string]Limits `json:"host_profiles,omitempty"`
}

type Snapshot struct {
	Revision int64
	Settings
}

func reportTimeout(seconds int) time.Duration {
	if seconds == 0 {
		return DefaultReportTimeout
	}
	return time.Duration(seconds) * time.Second
}

func (s Settings) HostTimeout() time.Duration   { return reportTimeout(s.HostSeconds) }
func (s Settings) RunnerTimeout() time.Duration { return reportTimeout(s.RunnerSeconds) }

func (s Settings) StartsPausedFor(name string) bool {
	return s.StartsPaused || s.DrainingHosts[name]
}

// Both timers use the same agent report. A runner cannot outlast its host.
func (s Settings) EffectiveRunnerTimeout() time.Duration {
	return min(s.HostTimeout(), s.RunnerTimeout())
}

func (s Settings) Installation(id int64) string {
	if state := s.Installations[id]; state != "" {
		return state
	}
	return Active
}

func RepositoryKey(installation, repo int64) string {
	return strconv.FormatInt(installation, 10) + "/" + strconv.FormatInt(repo, 10)
}

func (s Settings) Observes(installation, repo int64) bool {
	return s.Installation(installation) != Disconnected && !s.ExcludedRepos[RepositoryKey(installation, repo)]
}

func (s Settings) Schedules(installation, repo int64) bool {
	return !s.StartsPaused && s.Installation(installation) == Active && s.Observes(installation, repo)
}

type Audit struct {
	Actor, Action, Target, Detail string
	At                            time.Time
}

type Store struct{ db *sql.DB }

func Open(ctx context.Context, path string) (*Store, error) {
	db, err := sqlite.Open(ctx, path, schema)
	if err != nil {
		return nil, err
	}
	return &Store{db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

type dbReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func read(ctx context.Context, db dbReader) (Snapshot, error) {
	var snapshot Snapshot
	var raw string
	if err := db.QueryRowContext(ctx, "SELECT revision, data FROM operator_settings WHERE id=1").Scan(&snapshot.Revision, &raw); err != nil {
		return snapshot, err
	}
	err := json.Unmarshal([]byte(raw), &snapshot.Settings)
	return snapshot, err
}

func (s *Store) Read(ctx context.Context) (Snapshot, error) {
	if s == nil {
		return Snapshot{}, nil
	}
	return read(ctx, s.db)
}

func (s *Store) Change(ctx context.Context, audit Audit, change func(*Settings) error) error {
	return s.change(ctx, audit, nil, change)
}

// ReleaseRestore compares the reviewed policy inside the audit transaction.
// Scheduling must be resumed separately after a successful release.
func (s *Store) ReleaseRestore(ctx context.Context, revision int64, digest string) error {
	return s.change(ctx, Audit{Actor: "admin", Action: "release infrastructure restore", Detail: digest}, &revision, func(settings *Settings) error {
		if !settings.ProviderRestoreLock || !settings.StartsPaused {
			return errors.New("restore review expired")
		}
		settings.ProviderRestoreLock = false
		return nil
	})
}

func (s *Store) change(ctx context.Context, audit Audit, revision *int64, change func(*Settings) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := read(ctx, tx)
	if err != nil {
		return err
	}
	if revision != nil && current.Revision != *revision {
		return errors.New("restore review expired")
	}
	if err := change(&current.Settings); err != nil {
		return err
	}
	value, err := json.Marshal(current.Settings)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE operator_settings SET revision=revision+1, data=? WHERE id=1", string(value)); err != nil {
		return err
	}
	if err := record(ctx, tx, audit); err != nil {
		return err
	}
	return tx.Commit()
}

type writer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func record(ctx context.Context, db writer, item Audit) error {
	if item.Actor == "" || item.Action == "" || len(item.Detail) > 1024 {
		return errors.New("invalid audit entry")
	}
	_, err := db.ExecContext(ctx, "INSERT INTO audit (actor,action,target,detail,at) VALUES (?,?,?,?,?)",
		item.Actor, item.Action, item.Target, item.Detail, time.Now().UnixMilli())
	return err
}

func (s *Store) Record(ctx context.Context, item Audit) error { return record(ctx, s.db, item) }

func (s *Store) History(ctx context.Context, limit int) ([]Audit, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT actor,action,target,detail,at FROM audit ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Audit
	for rows.Next() {
		var item Audit
		var ts int64
		if err := rows.Scan(&item.Actor, &item.Action, &item.Target, &item.Detail, &ts); err != nil {
			return nil, err
		}
		item.At = time.UnixMilli(ts).UTC()
		result = append(result, item)
	}
	return result, rows.Err()
}

func (l Limits) String() string {
	maximum := "inherit"
	if l.Parallel != nil {
		maximum = strconv.Itoa(*l.Parallel)
	}
	return fmt.Sprintf("parallel=%s, CPU reserve=%d, RAM reserve=%d, disk reserve=%d, cache=%d bytes / %d hours",
		maximum, l.ReserveCPU, l.ReserveRAM, l.ReserveDisk, l.CacheBytes, l.CacheHours)
}
