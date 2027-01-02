package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/sqlite"
)

const (
	preparationTimeout = 45 * time.Second
	// GitHub requeues an assigned job if the runner has not picked it up
	// within 60 seconds. Allow that window to pass after removing routing labels.
	settleTime = 75 * time.Second
)

type gitHub interface {
	Queue(context.Context) ([]github.Demand, error)
	Recheck(context.Context, github.Demand) (bool, error)
	Assigned(context.Context, int64, int64) (github.ActualJob, error)
	VerifyGroup(context.Context, int64) error
	Create(context.Context, int64, string, string) (github.Registration, error)
	Find(context.Context, int64, string) (github.Runner, error)
	Runner(context.Context, int64, int64, string) (github.Runner, error)
	Drain(context.Context, int64, int64) error
	Delete(context.Context, int64, int64) error
}

type inventory interface {
	List(context.Context) ([]host.HostRecord, error)
}

type relay interface {
	Command(context.Context, string, int64, host.Assignment) error
	Clear(string, string)
	UpdateStatus(host.HostRecord) string
}

type Scheduler struct {
	db            *sql.DB
	config        Config
	github        gitHub
	hosts         inventory
	relay         relay
	log           *slog.Logger
	now           func() time.Time
	sent          map[string]bool
	backoff       map[int64]time.Time
	guestGate     func(context.Context) error
	guestJobLimit time.Duration
	operator      *control.Store
	policy        control.Snapshot
}

func (s *Scheduler) SetOperator(store *control.Store) { s.operator = store }

// OpenStore also supports VM reconciliation without any permanent runner hosts.
func OpenStore(ctx context.Context, path string) (*sql.DB, error) {
	db, err := sqlite.Open(ctx, path, schema, fifoSchema, historySchema, hostProfilesSchema, runnerSlotsSchema, vmClonesSchema, clonePlanSchema, pilotIdentitySchema, vmIdleSchema, guestAccessSchema, guestCacheSchema, templateSchema, guestNetworkSchema, monitoringSchema, diagnosticSchema, placementSchema)
	if err == nil {
		if e := PruneDiagnostics(ctx, db, time.Now()); e != nil {
			slog.Warn("guest diagnostic retention incomplete")
		}
	}
	return db, err
}

// Store is shared by reservations and VM provisioning. Scheduler owns its lifetime.
func (s *Scheduler) Store() *sql.DB { return s.db }

func Open(ctx context.Context, path string, config Config, gh *github.Pilot, hosts *host.Registry,
	relay *host.Controller, log *slog.Logger) (*Scheduler, error) {
	return open(ctx, path, config, gh, hosts, relay, log)
}

func open(ctx context.Context, path string, config Config, gh gitHub, hosts inventory, relay relay, log *slog.Logger) (*Scheduler, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	db, err := OpenStore(ctx, path)
	if err != nil {
		return nil, err
	}
	return &Scheduler{
		db: db, config: config, github: gh, hosts: hosts, relay: relay, log: log, now: time.Now,
		sent: map[string]bool{}, backoff: map[int64]time.Time{},
	}, nil
}

func (s *Scheduler) Close() error { return s.db.Close() }

func (s *Scheduler) Run(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := s.tick(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("pilot scheduling failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Scheduler) tick(ctx context.Context) error {
	policy, err := s.operator.Read(ctx)
	if err != nil {
		return err
	}
	s.policy = policy
	hosts, err := s.hosts.List(ctx)
	if err != nil {
		return err
	}
	active, err := s.reservations(ctx, false)
	if err != nil {
		return err
	}
	for _, current := range active {
		// Guest reservations are driven exclusively by their authenticated stream.
		if strings.HasPrefix(current.host, "vm:") {
			continue
		}
		work, cancel := context.WithTimeout(ctx, 25*time.Second)
		err := s.advance(work, current, findHost(hosts, current.host))
		cancel()
		if err != nil && ctx.Err() == nil {
			s.log.Warn("pilot assignment delayed", "assignment_id", current.id, "error", err)
		}
	}
	if s.policy.StartsPaused || s.config.VMOnly {
		return nil
	}
	// Reread reports and reservations after the external calls above.
	hosts, err = s.hosts.List(ctx)
	if err != nil {
		return err
	}
	active, err = s.reservations(ctx, false)
	if err != nil {
		return err
	}
	queue, err := s.github.Queue(ctx)
	if err != nil {
		return err
	}
	var available []host.HostRecord
	for _, agent := range hosts {
		if agent.ReportFresh(s.now(), policy.HostTimeout()) {
			available = append(available, agent)
		}
	}
	if job, agent, ok := s.selectJob(queue, active, available); ok {
		return s.reserve(ctx, agent, job)
	}
	return nil
}

func (s *Scheduler) selectJob(queue []github.Demand, active []reservation, hosts []host.HostRecord) (github.Demand, host.HostRecord, bool) {
	return s.selectJobExcept(queue, active, hosts, "")
}

func (s *Scheduler) selectJobExcept(queue []github.Demand, active []reservation, hosts []host.HostRecord, own string) (github.Demand, host.HostRecord, bool) {
	type target struct {
		installation int64
		profile      string
	}
	seen := make(map[target]int)
	for _, job := range queue {
		budget, enabled := s.config.Profiles[job.Profile]
		if !enabled || !s.policy.Schedules(job.Installation, job.Repository) || s.now().Before(s.backoff[job.Installation]) ||
			profileCount(active, job.Profile) >= maximum(budget.Parallel, s.policy.Profiles[job.Profile].Parallel) {
			continue
		}
		key := target{job.Installation, job.Profile}
		seen[key]++
		if seen[key] <= coverage(active, job.Installation, job.Profile) {
			continue
		}
		for _, agent := range hosts {
			if s.fits(agent, job.Profile, job.Installation, s.policy) && s.hostHasRoom(agent, job.Profile, active, own, s.policy) {
				return job, agent, true
			}
		}
	}
	return github.Demand{}, host.HostRecord{}, false
}

func (s *Scheduler) advance(ctx context.Context, r reservation, agent host.HostRecord) error {
	var runningJob bool
	if r.runner != 0 {
		actual, err := s.github.Assigned(ctx, r.installation, r.runner)
		if err != nil {
			return err
		}
		runningJob = actual.ID > 0 && !actual.Finished
		if actual.ID > 0 && (r.actualJob != actual.ID || r.actualRepo != actual.Repository) {
			r.actualJob, r.actualRepo = actual.ID, actual.Repository
			if err := s.save(ctx, r, r.phase, "GitHub assigned a job"); err != nil {
				return err
			}
			s.log.Info("pilot runner assigned", "assignment_id", r.id, "runner_id", r.runner, "job_id", r.actualJob)
		}
	}
	if !agent.ReportFresh(s.now(), s.policy.HostTimeout()) || agent.Generation != r.generation {
		// Do not queue lifecycle commands against a stale or re-enrolled host.
		s.relay.Clear(r.host, r.id)
		delete(s.sent, r.id)
		return s.save(ctx, r, r.phase, "Waiting for a fresh report from the reserved host")
	}
	status := statusOf(agent, r.id)
	switch r.phase {
	case reserved:
		return s.prepare(ctx, r, agent, status)
	case requesting, uncertain:
		return s.resolveUncertain(ctx, r)
	case canceling:
		return s.cancelReservation(ctx, r, status)
	case registered, draining:
		// Age limits never interrupt an assignment. A separate, explicit job
		// timeout applies only to a currently confirmed native guest job.
		if s.guestJobLimit > 0 && s.guestGate != nil && runningJob && status.Phase == host.Running && !s.policy.ProviderRestoreLock {
			var first int64
			if err := s.db.QueryRowContext(ctx, "SELECT min(at) FROM assignment_history WHERE assignment_id=? AND job_id=?", r.id, r.actualJob).Scan(&first); err != nil {
				return err
			}
			if !s.now().Before(time.UnixMilli(first).Add(s.guestJobLimit)) {
				if err := s.save(ctx, r, r.phase, "Guest job time limit reached"); err != nil {
					return err
				}
				return s.command(ctx, r, host.Stop, "")
			}
		}
		return s.monitor(ctx, r, status)
	default:
		return fmt.Errorf("unknown reservation state %q", r.phase)
	}
}

func (s *Scheduler) prepare(ctx context.Context, r reservation, agent host.HostRecord, status host.Status) error {
	if done(status) {
		return s.finish(ctx, r, status.Reason)
	}
	if s.policy.StartsPausedFor(r.host) || s.policy.Installation(r.installation) != control.Active {
		return s.save(ctx, r, canceling, "Operator paused this assignment before launch")
	}
	if s.now().Sub(r.changed) >= preparationTimeout || !s.fits(agent, r.profile, r.installation, s.policy) {
		return s.save(ctx, r, canceling, "Host preparation expired or resources changed")
	}
	if status.Phase != host.Prepared {
		if status.Phase != "" {
			return s.save(ctx, r, r.phase, "Host state requires reconciliation")
		}
		return s.command(ctx, r, host.Prepare, "")
	}
	if err := s.github.VerifyGroup(ctx, r.installation); err != nil {
		s.backoff[r.installation] = s.now().Add(time.Minute)
		if saveErr := s.save(ctx, r, canceling, "Runner group preflight failed"); saveErr != nil {
			return errors.Join(saveErr, err)
		}
		return err
	}
	needed, err := s.recheckDemand(ctx, r, agent)
	if err != nil {
		return err
	}
	if !needed {
		return s.save(ctx, r, canceling, "Reservation no longer covers the next eligible job")
	}
	ready, err := s.ready(ctx, r)
	if err != nil || !ready {
		return errors.Join(err, s.save(ctx, r, canceling, "Host no longer confirms readiness"))
	}
	if err := s.save(ctx, r, requesting, "Requesting JIT registration"); err != nil {
		return err
	}
	reg, err := s.github.Create(ctx, r.installation, r.id, r.profile)
	if err != nil {
		s.backoff[r.installation] = s.now().Add(time.Minute)
		// The API may have processed the POST before returning an error.
		// Leave the write-ahead intent intact. Recovery looks up this exact name.
		return err
	}
	r.runner = reg.Runner.ID
	r.phase, r.changed = requesting, s.now()
	if err := s.save(ctx, r, registered, "JIT registered, awaiting agent"); err != nil {
		return err
	}
	r.phase = registered
	needed, err = s.recheckDemand(ctx, r, agent)
	if err != nil || !needed {
		return errors.Join(err, s.save(ctx, r, canceling, "Demand could not be confirmed before delivery"))
	}
	ready, err = s.ready(ctx, r)
	if err != nil || !ready {
		return errors.Join(err, s.save(ctx, r, canceling, "Host stopped confirming readiness before delivery"))
	}
	if err := s.command(ctx, r, host.Start, reg.JIT); err != nil {
		return err
	}
	s.sent[r.id] = true
	return nil
}

func (s *Scheduler) ready(ctx context.Context, r reservation) (bool, error) {
	if s.guestGate != nil {
		if r.phase == registered {
			if err := s.github.VerifyGroup(ctx, r.installation); err != nil {
				return false, err
			}
		}
		if err := s.guestGate(ctx); err != nil {
			return false, err
		}
	}
	currentPolicy, err := s.operator.Read(ctx)
	if err != nil || currentPolicy.Revision != s.policy.Revision {
		return false, err
	}
	hosts, err := s.hosts.List(ctx)
	if err != nil {
		return false, err
	}
	current := findHost(hosts, r.host)
	return current.ReportFresh(s.now(), currentPolicy.HostTimeout()) && current.Generation == r.generation &&
		s.fits(current, r.profile, r.installation, s.policy) &&
		statusOf(current, r.id).Phase == host.Prepared && s.now().Sub(r.changed) < preparationTimeout, nil
}

func (s *Scheduler) recheckDemand(ctx context.Context, r reservation, agent host.HostRecord) (bool, error) {
	active, err := s.reservations(ctx, false)
	if err != nil {
		return false, err
	}
	active = slices.DeleteFunc(active, func(held reservation) bool { return held.id == r.id })
	queue, err := s.github.Queue(ctx)
	if err != nil {
		return false, err
	}
	for len(queue) > 0 {
		job, _, ok := s.selectJobExcept(queue, active, []host.HostRecord{agent}, r.id)
		if !ok || job.Installation != r.installation || job.Profile != r.profile {
			return false, nil
		}
		live, err := s.github.Recheck(ctx, job)
		if err != nil {
			return false, err
		}
		if live {
			return true, nil
		}
		queue = slices.DeleteFunc(queue, func(candidate github.Demand) bool { return candidate == job })
	}
	return false, nil
}

func (s *Scheduler) resolveUncertain(ctx context.Context, r reservation) error {
	if r.phase == uncertain && s.now().Sub(r.changed) < settleTime {
		return nil
	}
	runner, err := s.github.Find(ctx, r.installation, r.id)
	if err != nil {
		return err
	}
	if runner.ID > 0 {
		r.runner = runner.ID
		return s.save(ctx, r, canceling, "Recovered JIT registration without reusable credentials")
	}
	if r.phase == requesting {
		return s.save(ctx, r, uncertain, "Waiting to confirm absence of an ambiguous JIT registration")
	}
	if s.now().Sub(r.changed) >= settleTime {
		return s.save(ctx, r, canceling, "No registration found after reconciliation")
	}
	return nil
}

func (s *Scheduler) cancelReservation(ctx context.Context, r reservation, status host.Status) error {
	s.relay.Clear(r.host, r.id)
	delete(s.sent, r.id)
	switch status.Phase {
	case host.Starting, host.Running, host.Exited:
		if r.runner != 0 {
			return s.save(ctx, r, registered, "Agent already started the runner")
		}
		return s.save(ctx, r, r.phase, "Unexpected active runner requires reconciliation")
	case host.Blocked:
		return s.save(ctx, r, r.phase, "Agent cannot confirm cleanup")
	}
	if done(status) {
		return s.removeRegistration(ctx, r, "Reservation canceled and agent confirmed cleanup")
	}
	return s.command(ctx, r, host.Cancel, "")
}

func (s *Scheduler) monitor(ctx context.Context, r reservation, status host.Status) error {
	if done(status) {
		return s.removeRegistration(ctx, r, "Agent confirmed cleanup")
	}
	if status.Phase == host.Blocked {
		s.relay.Clear(r.host, r.id)
		return s.save(ctx, r, r.phase, "Agent cannot confirm runner state")
	}
	if status.Phase == host.Prepared || status.Phase == "" {
		if !s.sent[r.id] || s.now().Sub(r.changed) >= preparationTimeout ||
			s.policy.StartsPausedFor(r.host) || s.policy.Installation(r.installation) != control.Active {
			s.relay.Clear(r.host, r.id)
			return s.save(ctx, r, canceling, "Runner launch was not confirmed or is paused")
		}
	}
	if status.Phase != host.Running || (r.phase != draining && s.now().Sub(r.changed) < s.config.idle) {
		return nil
	}
	actual, err := s.github.Assigned(ctx, r.installation, r.runner)
	if err != nil {
		return err
	}
	if actual.ID > 0 && !actual.Finished {
		s.relay.Clear(r.host, r.id)
		return nil
	}
	if r.phase == draining && s.now().Sub(r.changed) < settleTime {
		return nil
	}
	remote, err := s.github.Runner(ctx, r.installation, r.runner, r.id)
	if err != nil {
		return err
	}
	if remote.Busy {
		s.relay.Clear(r.host, r.id)
		return nil
	}
	if r.phase != draining || len(remote.Labels) != 0 {
		s.relay.Clear(r.host, r.id)
		if remote.ID != 0 && len(remote.Labels) != 0 {
			if err := s.github.Drain(ctx, r.installation, r.runner); err != nil {
				return err
			}
		}
		return s.saveAt(ctx, r, draining, "Routing disabled, waiting before idle cleanup", s.now())
	}
	if s.now().Sub(r.changed) >= settleTime {
		return s.command(ctx, r, host.Stop, "")
	}
	return nil
}

func (s *Scheduler) removeRegistration(ctx context.Context, r reservation, reason string) error {
	if r.runner != 0 {
		remote, err := s.github.Runner(ctx, r.installation, r.runner, r.id)
		if err != nil {
			return err
		}
		if remote.Busy {
			return s.save(ctx, r, r.phase, "GitHub still reports the runner as busy")
		}
		if remote.ID != 0 {
			if err := s.github.Delete(ctx, r.installation, r.runner); err != nil {
				return err
			}
		}
	}
	return s.finish(ctx, r, reason)
}

func (s *Scheduler) finish(ctx context.Context, r reservation, reason string) error {
	s.relay.Clear(r.host, r.id)
	delete(s.sent, r.id)
	return s.save(ctx, r, closed, reason)
}

func (s *Scheduler) command(ctx context.Context, r reservation, action, jit string) error {
	whole, profile, local := s.policy.Hosts[r.host], s.policy.Profiles[r.profile], s.policy.HostProfiles[r.host][r.profile]
	return s.relay.Command(ctx, r.host, r.generation, host.Assignment{
		ID: r.id, Profile: r.profile, JIT: jit, Action: action, PolicyRevision: s.policy.Revision,
		InstallationID: r.installation, CacheBytes: smallest(whole.CacheBytes, profile.CacheBytes, local.CacheBytes),
		CacheHours: int(smallest(uint64(whole.CacheHours), uint64(profile.CacheHours), uint64(local.CacheHours))),
	})
}

func smallest(values ...uint64) uint64 {
	var result uint64
	for _, value := range values {
		if value != 0 && (result == 0 || value < result) {
			result = value
		}
	}
	return result
}

func (s *Scheduler) fits(agent host.HostRecord, profile string, installation int64, policy control.Snapshot) bool {
	budget, ok := s.config.Profiles[profile]
	_, enabledByOperator := policy.HostProfiles[agent.Name][profile]
	if !ok || agent.Poll == nil || agent.Poll.CleanupBlocked() || strings.HasPrefix(agent.Name, "vm:") != (s.guestGate != nil) || policy.DrainingHosts[agent.Name] ||
		(!slices.Contains(s.config.Hosts[agent.Name], profile) && !enabledByOperator) {
		return false
	}
	// Global scheduling can resume while this host is still updating.
	if s.relay.UpdateStatus(agent) == host.UpdatePending {
		return false
	}
	hostLimits, profileLimits, localLimits := policy.Hosts[agent.Name], policy.Profiles[profile], policy.HostProfiles[agent.Name][profile]
	if maximum(1, hostLimits.Parallel) == 0 || maximum(1, localLimits.Parallel) == 0 {
		return false
	}
	res := agent.Poll.Resources
	primaryDisk := res.DockerRoot
	platform := res.OS == "linux"
	if s.guestGate != nil {
		primaryDisk = res.WorkRoot
		platform = platform && slices.Contains(res.Installations, installation)
	} else if profile == "macos" {
		primaryDisk = res.WorkRoot
		accounts, managed := s.config.MacInstallations[agent.Name]
		platform = res.OS == "darwin" && res.Parallel == 1 && res.ToolchainError == "" && slices.Contains(res.Installations, installation) && (!managed || slices.Contains(accounts, installation))
	}
	if !slices.Contains(res.Profiles, profile) || !platform ||
		res.CPUs < budget.CPUs || !covers(uint64(res.CPUs-budget.CPUs), uint64(hostLimits.ReserveCPU), uint64(profileLimits.ReserveCPU), uint64(localLimits.ReserveCPU)) ||
		!covers(res.FreeRAM, budget.MemoryBytes, hostLimits.ReserveRAM, profileLimits.ReserveRAM, localLimits.ReserveRAM) || primaryDisk == "" {
		return false
	}
	for _, disk := range res.Disks {
		if disk.Path == primaryDisk && covers(disk.FreeBytes, budget.MinFreeBytes, hostLimits.ReserveDisk, profileLimits.ReserveDisk, localLimits.ReserveDisk) {
			return res.WorkRoot == "" || res.WorkRoot == primaryDisk || slices.ContainsFunc(res.Disks, func(item host.Disk) bool {
				return item.Path == res.WorkRoot && covers(item.FreeBytes, budget.MinFreeBytes,
					hostLimits.ReserveDisk, profileLimits.ReserveDisk, localLimits.ReserveDisk)
			})
		}
	}
	return false
}

func maximum(configured int, override *int) int {
	if override != nil {
		return min(configured, *override)
	}
	return configured
}

func covers(available uint64, requirements ...uint64) bool {
	for _, amount := range requirements {
		if amount > available {
			return false
		}
		available -= amount
	}
	return true
}
func statusOf(agent host.HostRecord, id string) host.Status {
	for _, status := range agent.Poll.Statuses {
		if status.ID == id {
			return status
		}
	}
	return host.Status{}
}

func findHost(hosts []host.HostRecord, name string) host.HostRecord {
	for _, agent := range hosts {
		if agent.Name == name {
			return agent
		}
	}
	return host.HostRecord{}
}

func done(status host.Status) bool {
	return status.Phase == host.Cleaned || status.Phase == host.Rejected
}

func profileCount(active []reservation, profile string) int {
	count := 0
	for _, r := range active {
		if r.profile == profile {
			count++
		}
	}
	return count
}

func (s *Scheduler) hostMaximum(agent host.HostRecord, policy control.Snapshot) int {
	return maximum(s.config.RunnerSlots(agent.Name, agent.Poll.Resources.Parallel), policy.Hosts[agent.Name].Parallel)
}

func (s *Scheduler) profileMaximum(agent host.HostRecord, profile string, policy control.Snapshot) int {
	return maximum(s.config.RunnerProfileSlots(agent.Name, profile, agent.Poll.Resources), policy.HostProfiles[agent.Name][profile].Parallel)
}

func (s *Scheduler) hostHasRoom(agent host.HostRecord, profile string, active []reservation, own string, policy control.Snapshot) bool {
	holds := map[string]string{}
	var pendingMemory uint64
	var pendingDisk uint64
	for _, row := range active {
		if row.host == agent.Name && row.id != own {
			holds[row.id] = row.profile
			status := statusOf(agent, row.id)
			if status.Phase == "" || status.Phase == host.Prepared {
				pendingMemory += s.config.Profiles[row.profile].MemoryBytes
				pendingDisk += s.config.Profiles[row.profile].MinFreeBytes
			}
		}
	}
	for _, status := range agent.Poll.Statuses {
		if status.ID != own && !done(status) {
			holds[status.ID] = status.Profile
		}
	}
	if len(holds) >= s.hostMaximum(agent, policy) {
		return false
	}
	budget := s.config.Profiles[profile]
	whole, general, local := policy.Hosts[agent.Name], policy.Profiles[profile], policy.HostProfiles[agent.Name][profile]
	cpus, memory := budget.CPUs+whole.ReserveCPU+general.ReserveCPU+local.ReserveCPU, budget.MemoryBytes
	same := 0
	for _, held := range holds {
		other, known := s.config.Profiles[held]
		if !known {
			return false
		}
		if held == profile {
			same++
		}
		cpus += other.CPUs
		memory += other.MemoryBytes
	}
	res := agent.Poll.Resources
	if same >= s.profileMaximum(agent, profile, policy) || cpus > res.CPUs ||
		!covers(res.FreeRAM, pendingMemory, budget.MemoryBytes, whole.ReserveRAM, general.ReserveRAM, local.ReserveRAM) {
		return false
	}
	if res.TotalRAM != 0 && !covers(res.TotalRAM, memory, whole.ReserveRAM, general.ReserveRAM, local.ReserveRAM) {
		return false
	}
	for _, disk := range res.Disks {
		if (disk.Path == res.DockerRoot || disk.Path == res.WorkRoot) &&
			!covers(disk.FreeBytes, pendingDisk, budget.MinFreeBytes, whole.ReserveDisk, general.ReserveDisk, local.ReserveDisk) {
			return false
		}
	}
	return true
}

func coverage(active []reservation, installation int64, profile string) int {
	count := 0
	for _, r := range active {
		if r.installation == installation && r.profile == profile && r.actualJob == 0 &&
			r.phase != canceling && r.phase != draining {
			count++
		}
	}
	return count
}
