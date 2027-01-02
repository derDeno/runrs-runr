package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
)

// GuestPilot is an isolated one-slot scheduler using the regular reservation journal.
// The host namespace cannot collide with manually enrolled host names.
type GuestPilot struct {
	diagnostic             guestDiagnostic
	diagnosticWarning      bool
	s                      *Scheduler
	binding                host.GuestBinding
	manifest               host.GuestManifest
	record                 host.HostRecord
	installation           int64
	profile, id, phase     string
	pending                *host.Assignment
	sent, finished         bool
	cache                  host.GuestCachePolicy
	probing                bool
	attempts               int
	retryAt, verifiedUntil time.Time
}

type GuestConfig struct {
	PickupTimeout  time.Duration `json:"-"`
	JobTimeout     time.Duration `json:"-"`
	GitHubConfig   string
	Cache          host.GuestCachePolicy
	PoolLimit      int
	InstallationID int64
	Profile        string
	Budget         Profile
	Manifest       host.GuestManifest
}

func (cfg GuestConfig) Validate() error {
	m := cfg.Manifest
	if !m.Trust.Valid() || !cfg.Cache.Valid() || cfg.InstallationID <= 0 || !identifier.MatchString(cfg.Profile) || cfg.Profile == "macos" ||
		cfg.PoolLimit < 0 || cfg.PoolLimit > 16 || cfg.Budget.Parallel != 1 || cfg.Budget.CPUs < 1 || cfg.Budget.MemoryBytes == 0 || cfg.Budget.MinFreeBytes == 0 ||
		m.OS != "linux" || (m.Arch != "amd64" && m.Arch != "arm64") ||
		m.AgentVersion == "" || m.RunnerVersion == "" || m.RunnerDir != "/opt/runrs-runr/runner" {
		return errors.New("invalid native guest policy or manifest")
	}
	return nil
}

func NewGuestPilot(db *sql.DB, operator *control.Store, gh gitHub, cfg GuestConfig, b host.GuestBinding, gate func(context.Context) error) (*GuestPilot, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg.Budget.Parallel = max(1, cfg.PoolLimit)
	name := "vm:" + b.InstanceID
	g := &GuestPilot{cache: cfg.Cache, binding: b, manifest: cfg.Manifest, installation: cfg.InstallationID, profile: cfg.Profile, record: host.HostRecord{Name: name, Generation: b.Generation, Enrollment: "enrolled"}}
	g.s = &Scheduler{db: db, operator: operator, github: gh, hosts: g, relay: g, now: time.Now, log: slog.Default(), sent: map[string]bool{}, backoff: map[int64]time.Time{},
		config: Config{Hosts: map[string][]string{name: {cfg.Profile}}, Profiles: map[string]Profile{cfg.Profile: cfg.Budget}, ParallelPerHost: 1, idle: 2 * time.Minute}}
	if cfg.PickupTimeout > 0 {
		g.s.config.idle = cfg.PickupTimeout
	}
	g.s.guestJobLimit = cfg.JobTimeout
	g.s.guestGate = func(ctx context.Context) error {
		if gate == nil || g.sent || !g.s.now().Before(b.ExpiresAt) {
			return errors.New("guest authorization expired")
		}
		return gate(ctx)
	}
	return g, nil
}

func (g *GuestPilot) List(context.Context) ([]host.HostRecord, error) {
	return []host.HostRecord{g.record}, nil
}
func (g *GuestPilot) UpdateStatus(host.HostRecord) string { return "" }
func (g *GuestPilot) Clear(_, id string) {
	if g.pending != nil && g.pending.ID == id {
		g.pending = nil
	}
}
func (g *GuestPilot) Command(ctx context.Context, name string, generation int64, a host.Assignment) error {
	b := g.binding
	if !a.Valid() || a.ID != g.id || name != g.record.Name || generation != b.Generation || a.Profile != g.profile || a.InstallationID != g.installation || g.pending != nil {
		return errors.New("unexpected guest command")
	}
	if a.Action == host.Start {
		if g.sent || g.phase != host.Prepared || !g.s.now().Before(b.ExpiresAt) {
			return errors.New("guest cannot receive another launch")
		}
		// Commit before returning the secret to the transport. Lost replies never retry.
		result, err := g.s.db.ExecContext(ctx, `UPDATE vm_instances SET consumed_at=? WHERE instance_id=? AND generation=? AND lower(guest_uuid)=? AND state='running' AND consumed_at IS NULL AND template_test=0 AND (manifest_key='' OR template_result='Passed')
 AND EXISTS(SELECT 1 FROM vm_operations WHERE instance_id=? AND generation=? AND action='pilot-clone' AND request_id=?)
 AND NOT EXISTS(SELECT 1 FROM vm_guest_access WHERE instance_id=vm_instances.instance_id)
 AND NOT EXISTS(SELECT 1 FROM vm_operations WHERE instance_id=? AND result IS NULL)`, g.s.now().UnixMilli(), b.InstanceID, b.Generation, b.UUID, b.InstanceID, b.Generation, b.PlanID, b.InstanceID)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("guest already consumed or changed")
		}
		g.sent = true
		g.saveDiagnostic(ctx, guestDiagnostic{start: g.s.now().UnixMilli()})
	}
	if g.sent && (a.Action == host.Cancel || a.Action == host.Stop) && g.diagnostic.stop == 0 && g.diagnostic.end == 0 {
		d := g.diagnostic
		d.stop = g.s.now().UnixMilli()
		g.saveDiagnostic(ctx, d)
	}
	g.pending = &a
	return nil
}

func (g *GuestPilot) Poll(ctx context.Context, p host.GuestReport) (host.GuestReply, error) {
	var empty host.GuestReply
	s := g.s
	if !p.Diagnostics.Valid() ||
		p.Diagnostics != 0 && (!g.sent || p.Phase != host.Running && p.Phase != host.Exited) ||
		p.Diagnostics&host.DiagLaunch != 0 && (p.Phase != host.Exited || p.ExitCode != 125) {
		return empty, errors.New("invalid guest diagnostics")
	}
	if g.finished || p.Probe != nil || p.Manifest != g.manifest || !g.manifest.Trust.Matches(p) || p.CPUs < 1 || p.TotalRAM == 0 || p.FreeRAM > p.TotalRAM || p.ExitCode < 0 || p.ExitCode > 255 || (p.Phase != host.Exited && p.ExitCode != 0) {
		return empty, errors.New("guest prerequisites or status mismatch")
	}
	if p.ID != g.id || (p.Phase != g.phase && !(g.phase == host.Running && p.Phase == host.Exited)) {
		return empty, errors.New("unexpected guest assignment or phase")
	}
	policy, err := s.operator.Read(ctx)
	if err != nil {
		return empty, err
	}
	s.policy = policy
	if !g.sent && (policy.ProviderRestoreLock || !s.now().Before(g.binding.ExpiresAt)) {
		return empty, errors.New("guest launch blocked")
	}
	if !g.sent && g.manifest.Trust != "" {
		// The privileged flow is exclusive to approved, probed full clones.
		var verified bool
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM vm_instances i JOIN vm_operations o USING(instance_id,generation)
 WHERE i.instance_id=? AND i.generation=? AND lower(i.guest_uuid)=? AND i.state='running' AND i.consumed_at IS NULL
 AND i.template_test=0 AND length(i.manifest_key)=64 AND i.template_result='Passed' AND o.action='pilot-clone' AND o.request_id=?)`,
			g.binding.InstanceID, g.binding.Generation, g.binding.UUID, g.binding.PlanID).Scan(&verified); err != nil || !verified {
			return empty, errors.New("guest trust has not been verified")
		}
	}
	if g.probing || p.CacheResult != "" {
		if !g.probing || g.id != "" || p.CacheResult == "" {
			return empty, errors.New("unexpected guest cache report")
		}
		g.probing = false
		if err := g.recordCache(ctx, p.CacheResult); err != nil {
			return empty, err
		}
	}
	dir := p.Manifest.RunnerDir
	g.record.SeenAt = s.now()
	g.record.Poll = &host.Poll{Version: host.Version, Resources: host.Resources{OS: "linux", Arch: p.Manifest.Arch, CPUs: p.CPUs, FreeRAM: p.FreeRAM, TotalRAM: p.TotalRAM, WorkRoot: dir, Disks: []host.Disk{{Path: dir, FreeBytes: p.FreeDisk}}, Parallel: 1, Profiles: []string{g.profile}, Installations: []int64{g.installation}}}
	active, err := s.reservations(ctx, false)
	if err != nil {
		return empty, err
	}
	if g.id == "" {
		if slices.ContainsFunc(active, func(r reservation) bool { return r.host == g.record.Name }) {
			return empty, errors.New("guest already reserved")
		}
		if policy.StartsPausedFor(g.record.Name) {
			return empty, errors.New("guest scheduling paused")
		}
		queue, err := s.github.Queue(ctx)
		if err != nil {
			return empty, err
		}
		queue = slices.DeleteFunc(queue, func(j github.Demand) bool { return j.Installation != g.installation || j.Profile != g.profile })
		job, _, ok := s.selectJob(queue, active, []host.HostRecord{g.record})
		if !ok {
			return empty, nil
		}
		// A failed cache check must never leave a reservation or issue JIT credentials.
		if g.cache.Mode != "" && !s.now().Before(g.verifiedUntil) {
			if s.now().Before(g.retryAt) {
				return empty, nil
			}
			g.probing = true
			g.attempts++
			cache := g.cache
			return host.GuestReply{Cache: &cache}, nil
		}
		if err := s.reserveDemand(ctx, g.record, job, len(queue)); err != nil {
			return empty, err
		}
		active, err = s.reservations(ctx, false)
		if err != nil {
			return empty, err
		}
		active = g.local(active)
		if len(active) == 0 {
			return empty, nil
		}
		g.id = active[0].id
	} else {
		g.record.Poll.Statuses = []host.Status{{ID: g.id, Profile: g.profile, Phase: p.Phase}}
	}
	active = g.local(active)
	if len(active) != 1 || active[0].id != g.id || !g.owns(active[0]) {
		return empty, errors.New("guest reservation changed")
	}
	r := active[0]
	g.observeDiagnostic(ctx, p)
	if p.Phase == host.Exited {
		g.phase = host.Exited
		// Guest diagnostics do not establish the GitHub runner state.
		if err := s.advance(ctx, r, g.record); err != nil {
			return empty, err
		}
		active, err = s.reservations(ctx, false)
		if err != nil {
			return empty, err
		}
		active = g.local(active)
		if len(active) == 1 {
			if err := s.removeRegistration(ctx, active[0], "Native runner exited"); err != nil {
				return empty, err
			}
		}
		busy, err := s.Active(ctx, g.record.Name, 0)
		if err != nil {
			return empty, err
		}
		g.finished = !busy
		return host.GuestReply{Finished: g.finished}, nil
	}
	if err := s.advance(ctx, r, g.record); err != nil {
		// An ambiguous POST remains journaled for exact-name reconciliation.
		return empty, err
	}
	a := g.pending
	g.pending = nil
	if a != nil {
		switch a.Action {
		case host.Prepare:
			g.phase = host.Prepared
		case host.Start:
			g.phase = host.Running
		case host.Stop, host.Cancel:
			g.phase = host.Exited
		}
	}
	return host.GuestReply{Assignment: a}, nil
}

func (g *GuestPilot) local(rows []reservation) []reservation {
	return slices.DeleteFunc(rows, func(r reservation) bool { return r.host != g.record.Name })
}

func (g *GuestPilot) owns(r reservation) bool {
	return r.host == g.record.Name && r.generation == g.binding.Generation && r.installation == g.installation && r.profile == g.profile
}

// ReconcileStopped is only called after independent confirmation of power-off.
func (g *GuestPilot) ReconcileStopped(ctx context.Context) error {
	s := g.s
	rows, err := s.reservations(ctx, false)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.host != g.record.Name {
			continue
		}
		if !g.owns(r) {
			return errors.New("guest recovery policy differs from reservation")
		}
		if r.phase == requesting || r.phase == uncertain {
			if err := s.resolveUncertain(ctx, r); err != nil {
				return err
			}
			return errors.New("checking ambiguous registration; repeat reconciliation after 75 seconds")
		}
		if err := s.removeRegistration(ctx, r, "Guest stopped and registration reconciled"); err != nil {
			return err
		}
		if active, err := s.Active(ctx, r.host, 0); err != nil || active {
			return errors.New("guest registration still active")
		}
	}
	return nil
}

var errCacheBlocked = errors.New("guest cache policy blocked launch")

// A legacy agent may close the strict stream when asked to check a cache.
// Never retry enrollment of that generation or silently switch to direct.
func (g *GuestPilot) AbortCacheCheck(ctx context.Context) error {
	if g.finished || g.id != "" || g.attempts == 0 {
		return nil
	}
	err := g.recordCache(ctx, host.GuestInterrupted)
	if errors.Is(err, errCacheBlocked) {
		return nil
	}
	return err
}

func (g *GuestPilot) recordCache(ctx context.Context, result string) error {
	now := g.s.now()
	allowed := g.cache.Allows(result)
	retry := false
	switch result {
	case host.GuestUnavailable, host.GuestDisabled:
		retry = !allowed && g.attempts < 3
	case host.GuestMirror, host.GuestDenied, host.GuestTLS, host.GuestTool, host.GuestInvalid, host.GuestInterrupted:
	default:
		return errors.New("unknown guest cache result")
	}
	decision := "blocked"
	switch {
	case retry:
		decision = "waiting"
	case result == host.GuestMirror:
		decision = "mirror"
	case allowed:
		decision = "direct"
	}
	// On terminal failure retire the bound one-shot generation. Normal
	// shutdown and disposal still require the regular provider checks.
	b := g.binding
	res, err := g.s.db.ExecContext(ctx, `UPDATE vm_instances SET cache_mode=?,cache_result=?,cache_decision=?,cache_checked_at=?,
 consumed_at=CASE WHEN ? THEN ? ELSE consumed_at END
 WHERE instance_id=? AND generation=? AND lower(guest_uuid)=? AND state='running' AND consumed_at IS NULL
 AND EXISTS(SELECT 1 FROM vm_operations WHERE instance_id=? AND generation=? AND request_id=? AND action='pilot-clone')
 AND NOT EXISTS(SELECT 1 FROM reservations WHERE host=? AND phase!='closed')`,
		g.cache.Mode, result, decision, now.UnixMilli(), !allowed && !retry, now.UnixMilli(), b.InstanceID, b.Generation, b.UUID, b.InstanceID, b.Generation, b.PlanID, g.record.Name)
	if err != nil {
		return err
	}
	if count, err := res.RowsAffected(); err != nil || count != 1 {
		return errors.New("guest changed during cache check")
	}
	g.s.log.Info("native Playwright cache decision", "instance", b.InstanceID, "generation", b.Generation, "profile", g.profile, "mode", g.cache.Mode, "result", result, "decision", decision)
	if retry {
		g.retryAt = now.Add(time.Duration(g.attempts) * 2 * time.Second)
		return nil
	}
	if !allowed {
		g.finished = true
		return errCacheBlocked
	}
	g.attempts = 0
	g.verifiedUntil = now.Add(10 * time.Second)
	return nil
}
