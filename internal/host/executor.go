package host

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strings"

	"github.com/derDeno/runrs-runr/internal/sqlite"
)

//go:embed tasks.sql
var tasksSchema string

//go:embed 002_profile_cache.sql
var cacheSchema string

const (
	DefaultDockerImage = "docker:29.10.2-dind"
	MinDockerMemory    = 256 << 20
)

func ValidCacheOrigin(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 512 && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && raw == "https://"+u.Host
}

type Profile struct {
	Parallel       int    `json:"parallel,omitempty"`
	Image          string `json:"image"`
	RunnerContract string `json:"runner_contract,omitempty"`
	CPUs           int    `json:"cpus"`
	MemoryBytes    uint64 `json:"memory_bytes"`
	MinFreeBytes   uint64 `json:"min_free_bytes"`
	CacheKind      string `json:"cache_kind,omitempty"`
	CacheVersion   string `json:"cache_version,omitempty"`
	DockerImage    string `json:"docker_image,omitempty"`
	// Accepted in existing agent files, cleared when loading a Docker profile.
	DockerRAM        uint64          `json:"docker_memory_bytes,omitempty"`
	DockerMilliCPU   int             `json:"docker_millicpus,omitempty"`
	Execution        *LinuxExecution `json:"execution,omitempty"`
	RequireUniversal bool            `json:"require_universal,omitempty"`
	PlaywrightCache  string          `json:"playwright_cache,omitempty"`
	sandbox          string
}

// LinuxExecution describes the local policy, independent of the GitHub label.
// Only the host configuration can select these capabilities.
type LinuxExecution struct {
	Sudo   bool          `json:"sudo,omitempty"`
	Docker bool          `json:"docker,omitempty"`
	Caches PackageCaches `json:"caches,omitzero"`
}

type PackageCaches struct {
	NPM    bool `json:"npm,omitempty"`
	Pip    bool `json:"pip,omitempty"`
	Pub    bool `json:"pub,omitempty"`
	Gradle bool `json:"gradle,omitempty"`
}

// Linux resolves old bundles without rewriting them. The original JSON is part
// of the identity checked when resuming an already prepared container.
func (p Profile) Linux() LinuxExecution {
	if p.Execution != nil {
		return *p.Execution
	}
	switch p.CacheKind {
	case "general":
		return LinuxExecution{Sudo: true, Docker: true, Caches: PackageCaches{NPM: true, Pip: true}}
	case "android":
		return LinuxExecution{Caches: PackageCaches{Pub: true, Gradle: true}}
	default:
		return LinuxExecution{}
	}
}

// The private daemon needs an exclusive data directory even with all package
// caches disabled. Plain jobs keep their workspace inside the runner container.
func (p Profile) NeedsStorage() bool {
	execution := p.Linux()
	return p.CacheKind == "macos" || execution.Docker || execution.Caches != (PackageCaches{})
}

type container struct {
	ID           string
	State        string
	ExitCode     int
	ProfileHash  string
	cgroupParent string
}

type engine interface {
	Inspect(context.Context, string) (container, error)
	Create(context.Context, string, Profile) (container, error)
	Start(container, string) error
	Stop(context.Context, container) error
	Remove(context.Context, container) error
}

var errMissing = errors.New("runner container not found")

type executor struct {
	db       *sql.DB
	engine   engine
	profiles map[string]Profile
	parallel int
}

func openExecutor(ctx context.Context, path string, engine engine, profiles map[string]Profile) (*executor, error) {
	db, err := sqlite.Open(ctx, path, tasksSchema, cacheSchema)
	if err != nil {
		return nil, err
	}
	return &executor{db: db, engine: engine, profiles: profiles, parallel: 1}, nil
}

func (e *executor) statuses(ctx context.Context) ([]Status, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT id, profile, phase, reason, exit_code FROM tasks
		WHERE phase NOT IN ('cleaned', 'rejected') OR rowid IN (SELECT rowid FROM tasks ORDER BY updated DESC LIMIT 100)
		ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var statuses []Status
	for rows.Next() {
		var status Status
		if err := rows.Scan(&status.ID, &status.Profile, &status.Phase, &status.Reason, &status.ExitCode); err != nil {
			return nil, err
		}
		statuses = append(statuses, status)
	}
	return statuses, rows.Err()
}

func (e *executor) set(ctx context.Context, status Status) error {
	_, err := e.db.ExecContext(ctx, `
		INSERT INTO tasks (id, profile, phase, reason, exit_code) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET phase = excluded.phase, reason = excluded.reason,
			exit_code = excluded.exit_code, updated = unixepoch('subsec')`,
		status.ID, status.Profile, status.Phase, status.Reason, status.ExitCode)
	return err
}

func (e *executor) observe(ctx context.Context, statuses []Status) error {
	for _, status := range statuses {
		switch status.Phase {
		case Starting, Running, Blocked:
		default:
			continue
		}
		item, err := e.engine.Inspect(ctx, status.ID)
		switch {
		case err != nil || item.State == "dead":
			status.Phase, status.Reason = Blocked, "runner state unavailable"
		case item.State == "running":
			status.Phase, status.Reason = Running, ""
		case item.State == "exited":
			status.Phase, status.Reason, status.ExitCode = Exited, "", &item.ExitCode
		case item.State == "created":
			status.Phase, status.Reason = Blocked, "start not confirmed"
			if native, ok := e.engine.(interface{ recordInterruptedStart(string) error }); ok {
				if err := native.recordInterruptedStart(status.ID); err != nil {
					return err
				}
			}
		default:
			status.Phase, status.Reason = Blocked, "unexpected runner state"
		}
		if err := e.set(ctx, status); err != nil {
			return err
		}
	}
	return nil
}

func (e *executor) cleanup(ctx context.Context, statuses []Status) error {
	for _, status := range statuses {
		if status.Phase != Exited {
			continue
		}
		err := e.cleanResources(ctx, status.ID, "exited")
		if err != nil {
			status.Reason = "cleanup not confirmed"
		} else {
			status.Phase, status.Reason = Cleaned, ""
		}
		if err := e.finalize(ctx, status); err != nil {
			return err
		}
	}
	return nil
}

func (e *executor) accept(ctx context.Context, command Assignment, resources Resources, diskPath string) error {
	if !validAssignment(command) {
		return errors.New("invalid assignment")
	}
	status := Status{ID: command.ID, Profile: command.Profile, Phase: Prepared}
	var current Status
	var confirmed string
	err := e.db.QueryRowContext(ctx, "SELECT id, profile, phase, reason, exit_code, cache_key FROM tasks WHERE id = ?", command.ID).
		Scan(&current.ID, &current.Profile, &current.Phase, &current.Reason, &current.ExitCode, &confirmed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	found := err == nil
	if found && current.Profile != command.Profile {
		return errors.New("assignment profile changed")
	}
	if command.action() == Cancel || command.action() == Stop {
		return e.retire(ctx, command.action(), status, current, found)
	}
	if !found && command.Action == Start {
		status.Phase, status.Reason = Blocked, "local preparation has not been recorded"
		return e.set(ctx, status)
	}
	if found && current.Phase != Prepared {
		return e.set(ctx, current)
	}
	profile, allowed := e.profiles[command.Profile]
	fits, err := e.fits(ctx, command, profile, resources, diskPath)
	if err != nil {
		return err
	}
	switch {
	case !allowed:
		status.Reason = "profile is not allowed"
	case resources.OS == "darwin" && (command.Profile != "macos" || resources.ToolchainError != "" || !slices.Contains(resources.Profiles, command.Profile) || !slices.Contains(resources.Installations, command.InstallationID)):
		status.Reason = "native toolchain or installation account unavailable"
	case profile.NeedsStorage() && command.InstallationID <= 0:
		status.Reason = "managed cache requires a GitHub installation"
	default:
		status.Reason = fits
	}
	if status.Reason != "" {
		status.Phase = Rejected
		if found {
			if err := e.cleanResources(ctx, command.ID, "created"); err != nil {
				status.Phase, status.Reason = Blocked, "prepared runner cleanup not confirmed"
			}
		}
		return e.finalize(ctx, status)
	}
	if !found || command.action() == Prepare {
		// Persist preparation and report it before attempting a container launch.
		if err := e.set(ctx, status); err != nil {
			return err
		}
		if profile.NeedsStorage() {
			return e.trackCache(ctx, command, profile)
		}
		return nil
	}
	if profile.NeedsStorage() {
		for slot := 0; slot < max(1, profile.Parallel); slot++ {
			if confirmed == slotCacheKey(command, profile, slot) {
				profile.sandbox = confirmed
				break
			}
		}
	}
	if profile.sandbox != confirmed || (profile.NeedsStorage() && confirmed == "") {
		status.Phase, status.Reason = Blocked, "cache namespace changed after preparation"
		return e.set(ctx, status)
	}
	item, err := e.engine.Inspect(ctx, command.ID)
	if errors.Is(err, errMissing) {
		item, err = e.engine.Create(ctx, command.ID, profile)
	}
	if err != nil {
		status.Reason = "runner preparation failed"
		return e.set(ctx, status)
	}
	if item.State != "created" || item.ProfileHash != profileHash(profile) {
		status.Phase, status.Reason = Blocked, "runner state or profile does not match preparation"
		return e.set(ctx, status)
	}
	// Commit the start intent first. Recovery only inspects the container.
	status.Phase = Starting
	if err := e.set(ctx, status); err != nil {
		return err
	}
	if err := e.engine.Start(item, command.JIT); err != nil {
		status.Phase, status.Reason = Blocked, "start not confirmed"
		return e.set(ctx, status)
	}
	return nil
}

func (e *executor) fits(ctx context.Context, command Assignment, profile Profile, resources Resources, diskPath string) (string, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT profile, phase, reason FROM tasks WHERE id != ? AND phase NOT IN ('cleaned','rejected')`, command.ID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	count, cpu, memory, pendingMemory, pendingDisk := 0, profile.CPUs, profile.MemoryBytes, profile.MemoryBytes, profile.MinFreeBytes
	same := 0
	for rows.Next() {
		var name, phase, reason string
		if err := rows.Scan(&name, &phase, &reason); err != nil {
			return "", err
		}
		if (Status{Phase: phase, Reason: reason}).cleanupBlocked() {
			return "host cleanup not confirmed", nil
		}
		if resources.OS == "darwin" {
			return "host slots are occupied", nil
		}
		if name == command.Profile {
			same++
			if same >= max(1, profile.Parallel) {
				return "local profile is already occupied", nil
			}
		}
		other, exists := e.profiles[name]
		if !exists {
			return "active assignment has an unknown local budget", nil
		}
		count++
		cpu += other.CPUs
		memory += other.MemoryBytes
		if phase == Prepared {
			pendingMemory += other.MemoryBytes
			pendingDisk += other.MinFreeBytes
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	switch {
	case count >= e.parallel:
		return "host slots are occupied", nil
	case resources.CPUs < cpu || resources.FreeRAM < pendingMemory || (resources.TotalRAM != 0 && resources.TotalRAM < memory):
		return "insufficient CPU or memory", nil
	case !diskAvailable(resources.Disks, diskPath, pendingDisk) ||
		(resources.WorkRoot != "" && !diskAvailable(resources.Disks, resources.WorkRoot, pendingDisk)):
		return fmt.Sprintf("insufficient disk space: need %d bytes free on each required volume", pendingDisk), nil
	}
	return "", nil
}

func cacheKey(command Assignment, profile Profile) string {
	return slotCacheKey(command, profile, 0)
}

func slotCacheKey(command Assignment, profile Profile, slot int) string {
	if profile.Execution != nil {
		// Do not reuse writable storage across changes in local permissions.
		policy, _ := json.Marshal(profile.Execution)
		profile.CacheVersion += "\x00execution:" + string(policy)
	}
	// Keep the original cache for the first runner. Concurrent runners need
	// exclusive writable package caches and private Docker data directories.
	if slot > 0 {
		profile.CacheVersion += fmt.Sprintf("\x00slot-%d", slot)
	}
	digest := sha256.Sum256([]byte(profile.CacheVersion + "\x00" + profile.Image + "\x00" + profile.DockerImage))
	return fmt.Sprintf("i%d-%s-%s-%x", command.InstallationID, command.Profile, runtime.GOARCH, digest[:8])
}

func (e *executor) trackCache(ctx context.Context, command Assignment, profile Profile) error {
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var key string
	if err := tx.QueryRowContext(ctx, "SELECT cache_key FROM tasks WHERE id=?", command.ID).Scan(&key); err != nil {
		return err
	}
	if key == "" {
		for slot := 0; slot < max(1, profile.Parallel); slot++ {
			candidate := slotCacheKey(command, profile, slot)
			var busy bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE cache_key=?
				AND phase NOT IN ('cleaned','rejected'))`, candidate).Scan(&busy); err != nil {
				return err
			}
			if !busy {
				key = candidate
				break
			}
		}
		if key == "" {
			return errors.New("all cache slots are occupied")
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cache_usage (key,profile,last_used,max_bytes,max_hours) VALUES (?,?,unixepoch(),?,?)
		ON CONFLICT(key) DO UPDATE SET last_used=unixepoch(),max_bytes=excluded.max_bytes,max_hours=excluded.max_hours`,
		key, command.Profile, command.CacheBytes, command.CacheHours); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, "UPDATE tasks SET cache_key=? WHERE id=? AND (cache_key='' OR cache_key=?)", key, command.ID, key)
	if err != nil {
		return err
	}
	if count, err := res.RowsAffected(); err != nil || count != 1 {
		return errors.New("cache namespace changed after preparation")
	}
	return tx.Commit()
}

func (e *executor) retire(ctx context.Context, action string, status, current Status, found bool) error {
	if found && current.Phase != Prepared {
		if action == Stop && current.Phase == Running {
			item, err := e.engine.Inspect(ctx, current.ID)
			if err == nil && item.State == "running" {
				err = e.engine.Stop(ctx, item)
			}
			if err != nil {
				current.Reason = "runner stop not confirmed"
			}
		}
		return e.set(ctx, current)
	}
	if err := e.cleanResources(ctx, status.ID, "created"); err == nil {
		status.Phase = Cleaned
	} else {
		status.Phase, status.Reason = Blocked, "runner state does not allow cancellation"
	}
	return e.finalize(ctx, status)
}

func (e *executor) cleanResources(ctx context.Context, id, expected string) error {
	item, err := e.engine.Inspect(ctx, id)
	if err == nil && item.State != expected {
		return errors.New("runner state does not allow cleanup")
	}
	if err != nil && !errors.Is(err, errMissing) {
		return err
	}
	if managed, ok := e.engine.(interface {
		Clean(context.Context, string) error
	}); ok {
		return managed.Clean(ctx, id)
	}
	if err == nil {
		return e.engine.Remove(ctx, item)
	}
	return nil
}

func (e *executor) finalize(ctx context.Context, status Status) error {
	if status.Phase == Cleaned || status.Phase == Rejected {
		if _, err := e.db.ExecContext(ctx, `UPDATE cache_usage SET last_used=unixepoch()
			WHERE key=(SELECT cache_key FROM tasks WHERE id=?)`, status.ID); err != nil {
			return err
		}
	}
	return e.set(ctx, status)
}

func diskAvailable(disks []Disk, path string, minimum uint64) bool {
	for _, disk := range disks {
		if disk.Path == path {
			return disk.FreeBytes >= minimum
		}
	}
	return false
}

func containsNewline(value string) bool { return strings.ContainsAny(value, "\r\n") }

func profileHash(profile Profile) string {
	data, _ := json.Marshal(profile)
	return fmt.Sprintf("%x", sha256.Sum256(append(data, profile.sandbox...)))
}
