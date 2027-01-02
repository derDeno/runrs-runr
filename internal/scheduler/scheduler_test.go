package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/sqlite"
	"github.com/derDeno/runrs-runr/internal/state"
)

func TestFIFOAcrossOrganizationsAndControllerRestart(t *testing.T) {
	first := demand(100, 1)
	thisOrgAgain := demand(100, 2)
	second := demand(200, 3)
	f := newFixture(t, first, thisOrgAgain, second)
	f.tick()
	r := f.active(100, reserved)
	f.tick()
	f.command(r.id, host.Prepare)
	f.report(r.id, host.Prepared)
	f.tick()
	f.command(r.id, host.Start)
	if f.remote.creates != 1 || f.remote.checked[0] != first.Job {
		t.Fatal("expected the oldest job to cause exactly one JIT registration")
	}
	f.report(r.id, host.Running)
	// GitHub is free to give the new runner another matching job.
	f.remote.actual[r.id] = github.ActualJob{ID: thisOrgAgain.Job, Repository: thisOrgAgain.Repository}
	f.remote.drop(thisOrgAgain.Job)
	f.restart()
	f.tick()
	active := f.active(100, registered)
	if active.actualJob != thisOrgAgain.Job || f.remote.creates != 1 {
		t.Fatalf("actual GitHub assignment lost on restart: %+v", active)
	}
	f.report(r.id, host.Exited)
	f.tick()
	f.active(100, registered)
	f.report(r.id, host.Cleaned)
	f.tick()
	// GitHub took the second Aion job first. The older Aion job still gets the
	// next reservation ahead of the newer Velantos job.
	next := f.active(100, reserved)
	f.tick()
	f.report(next.id, host.Prepared)
	f.tick()
	f.command(next.id, host.Start)
	f.remote.actual[next.id] = github.ActualJob{ID: first.Job, Repository: first.Repository, Finished: true}
	f.remote.drop(first.Job)
	f.report(next.id, host.Cleaned)
	f.tick()
	last := f.active(200, reserved)
	f.tick()
	f.report(last.id, host.Prepared)
	f.tick()
	f.command(last.id, host.Start)
	if f.remote.creates != 3 || f.remote.deleted != 2 {
		t.Fatalf("unexpected runner operations: %+v", f.remote)
	}
}

func TestPendingAgentUpdateBlocksReservationsAfterResume(t *testing.T) {
	f := newFixture(t, demand(100, 1))
	f.host.updateStatus = host.UpdatePending
	f.tick()
	if busy, err := f.scheduler.Active(t.Context(), "linux", 0); err != nil || busy {
		t.Fatalf("reservation during update: busy=%v, err=%v", busy, err)
	}
	f.host.updateStatus = ""
	f.tick()
	f.active(100, reserved)
}

func TestCanceledHeadYieldsToOlderJobFromAnotherOrganization(t *testing.T) {
	f := newFixture(t, demand(100, 1), demand(200, 2), demand(100, 3))
	f.tick()
	r := f.active(100, reserved)
	f.tick()
	f.report(r.id, host.Prepared)
	f.remote.gone[1] = true
	f.tick()
	f.active(100, canceling)
	if f.remote.creates != 0 {
		t.Fatal("canceled head was replaced by a newer job from its organization")
	}
	f.tick()
	f.command(r.id, host.Cancel)
	f.report(r.id, host.Cleaned)
	f.tick()
	f.active(200, reserved)
}

func TestFIFOChoosesOldestEligibleJobAcrossHosts(t *testing.T) {
	first := demand(100, 1)
	first.Profile = "android"
	second := demand(200, 2)
	f := newFixture(t, first, second)
	f.scheduler.config.Profiles["android"] = f.scheduler.config.Profiles["general"]
	f.scheduler.config.Hosts["android-host"] = []string{"android"}
	other := f.host.record
	poll := *other.Poll
	other.Name = "android-host"
	other.Poll = &poll
	other.Poll.Resources.Profiles = []string{"android"}
	available := []host.HostRecord{f.host.record, other}
	queue := []github.Demand{first, second}
	job, agent, ok := f.scheduler.selectJob(queue, nil, available)
	if !ok || job != first || agent.Name != "android-host" {
		t.Fatalf("oldest job did not get its matching host: %+v, %s", job, agent.Name)
	}
	job, agent, ok = f.scheduler.selectJob(queue, nil, available[:1])
	if !ok || job != second || agent.Name != f.host.record.Name {
		t.Fatalf("ineligible queue head blocked an available host: %+v, %s", job, agent.Name)
	}
}

func TestFIFOMigrationPreservesExistingReservation(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := sqlite.Open(ctx, path, schema)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.ExecContext(ctx, `
		INSERT INTO reservations (id, host, generation, installation, organization, profile, phase, changed_at, runner_id)
		VALUES ('existing', 'linux', 1, 100, 'alpha', 'general', 'registered', 1234, 80);
		INSERT INTO turns (profile, installation) VALUES ('general', 100)`)
	closeErr := legacy.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("prepare prior schema: %v, %v", err, closeErr)
	}
	f := newFixture(t)
	f.db = path
	f.restart()
	r := f.active(100, registered)
	if r.id != "existing" || r.runner != 80 {
		t.Fatalf("migration changed existing reservation: %+v", r)
	}
	var oldTables int
	err = f.scheduler.db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name = 'turns'").Scan(&oldTables)
	if err != nil || oldTables != 0 {
		t.Fatalf("legacy rotation table still present: %d, %v", oldTables, err)
	}
}

func TestAbortedDemandDoesNotLaunchARunner(t *testing.T) {
	for _, duringPOST := range []bool{false, true} {
		t.Run(map[bool]string{false: "before JIT", true: "during JIT"}[duringPOST], func(t *testing.T) {
			f := newFixture(t, demand(200, 1), demand(100, 2))
			f.tick()
			r := f.active(200, reserved)
			f.tick()
			f.report(r.id, host.Prepared)
			if duringPOST {
				f.remote.dropOnCreate = 1
			} else {
				// SQLite still lists the job as queued until the REST recheck.
				f.remote.gone[1] = true
			}
			f.tick()
			f.active(200, canceling)
			f.tick()
			f.command(r.id, host.Cancel)
			f.report(r.id, host.Cleaned)
			f.tick()
			f.active(100, reserved)
			want := 0
			if duringPOST {
				want = 1
			}
			if f.remote.creates != want || f.remote.deleted != want || f.host.starts != 0 {
				t.Fatal("aborted demand started a runner or left a registered runner behind")
			}
		})
	}
}

func TestLostJITResponseIsRecoveredByNameWithoutRetry(t *testing.T) {
	f := newFixture(t, demand(100, 1), demand(200, 2))
	f.remote.loseResponse = true
	f.tick()
	r := f.active(100, reserved)
	f.tick()
	f.report(r.id, host.Prepared)
	f.tick()
	f.active(100, requesting)
	f.restart()
	f.tick()
	recovered := f.active(100, canceling)
	if recovered.runner == 0 || f.remote.creates != 1 {
		t.Fatal("expected the first registration to be found without reissuing POST")
	}
	f.tick()
	f.command(r.id, host.Cancel)
	f.report(r.id, host.Cleaned)
	f.tick()
	if next := f.active(100, reserved); next.id == r.id {
		t.Fatal("expected a fresh reservation for the oldest still queued job")
	}
	if f.remote.deleted != 1 || f.remote.creates != 1 || f.host.starts != 0 {
		t.Fatal("lost JIT configuration was reused or leaked another registration")
	}
}

func TestIdleRunnerDrainsBeforeStopAndBusyRunnerStaysOnline(t *testing.T) {
	f := newFixture(t, demand(100, 1))
	f.tick()
	r := f.active(100, reserved)
	f.tick()
	f.report(r.id, host.Prepared)
	f.tick()
	f.report(r.id, host.Running)
	f.now = f.now.Add(3 * time.Minute)
	f.remote.busy = true
	f.tick()
	f.active(100, registered)
	if f.remote.drained != 0 || f.host.last.Action == host.Stop {
		t.Fatal("busy runner was drained or stopped")
	}
	f.remote.busy = false
	f.tick()
	f.active(100, draining)
	f.now = f.now.Add(settleTime - time.Second)
	f.tick()
	if f.host.last.Action == host.Stop {
		t.Fatal("stop issued before GitHub pickup window")
	}
	f.now = f.now.Add(time.Second)
	f.remote.busy = true
	f.tick()
	if f.host.last.Action == host.Stop {
		t.Fatal("late GitHub assignment was interrupted")
	}
	f.remote.busy = false
	f.tick()
	f.command(r.id, host.Stop)
}

func TestRunnerOnlineFollowsCurrentHostReport(t *testing.T) {
	f := newFixture(t, demand(100, 1))
	f.tick()
	r := f.active(100, reserved)
	f.tick()
	f.report(r.id, host.Prepared)
	f.tick()
	r = f.active(100, registered)
	check := func(want bool) github.AssignmentView {
		t.Helper()
		items, err := f.scheduler.View(t.Context())
		if err != nil || len(items) != 1 || items[0].RunnerOnline != want {
			t.Fatalf("want runner online=%t, got %+v, %v", want, items, err)
		}
		return items[0]
	}
	f.host.record.LastSeen = f.host.record.SeenAt.UTC().Format(time.RFC3339)
	check(false)
	f.report("another-runner", host.Running)
	if item := check(false); item.RunnerLastSeen != "" || item.RunnerOfflineSince != "" {
		t.Fatal("attributed another runner's report to the assignment")
	}
	f.report(r.id, host.Running)
	f.now = f.now.Add(control.DefaultReportTimeout)
	if item := check(true); item.RunnerLastSeen != f.host.record.LastSeen || item.RunnerOfflineSince != "" {
		t.Fatalf("unexpected live report times: %+v", item)
	}
	deadline := f.now.UTC().Format(time.RFC3339)
	f.now = f.now.Add(time.Second)
	if item := check(false); item.RunnerOfflineSince != deadline || item.RunnerLastSeen != f.host.record.LastSeen {
		t.Fatalf("unexpected timeout: %+v", item)
	}
	f.report(r.id, host.Exited)
	if item := check(false); item.RunnerOfflineSince != "" {
		t.Fatal("assigned a timeout to a runner reported as exited")
	}
	f.report(r.id, host.Running)
	f.host.record.SeenAt = f.now
	f.host.record.LastSeen = f.now.UTC().Format(time.RFC3339)
	if item := check(true); item.RunnerOfflineSince != "" || item.RunnerLastSeen != f.host.record.LastSeen {
		t.Fatalf("unexpected timestamps after reconnect: %+v", item)
	}
	f.report(r.id, host.Exited)
	check(false)
	f.report(r.id, host.Running)
	f.host.record.Generation++
	check(false)
	f.host.record.Generation--
	f.host.record.Enrollment = "revoked"
	check(false)
	f.host.record.Enrollment = "enrolled"
	if err := f.scheduler.save(t.Context(), r, closed, "done"); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestRunnerGoesOfflineWhenEitherReportTimeoutExpires(t *testing.T) {
	f := newFixture(t, demand(100, 1))
	operator, err := control.Open(t.Context(), filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer operator.Close()
	f.scheduler.SetOperator(operator)
	setTimeouts := func(hostSeconds, runnerSeconds int) {
		t.Helper()
		err := operator.Change(t.Context(), control.Audit{Actor: "test", Action: "timeouts"}, func(settings *control.Settings) error {
			settings.HostSeconds, settings.RunnerSeconds = hostSeconds, runnerSeconds
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	setTimeouts(30, 10)
	f.host.record.SeenAt = f.now.Add(-20 * time.Second)
	if err := f.scheduler.tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	r := f.active(100, reserved)
	f.tick()
	f.report(r.id, host.Prepared)
	f.tick()
	f.report(r.id, host.Running)
	f.now = f.now.Add(12 * time.Second)
	check := func(wantOnline bool) {
		t.Helper()
		items, err := f.scheduler.View(t.Context())
		if err != nil || len(items) != 1 || items[0].RunnerOnline != wantOnline {
			t.Fatalf("want runner online=%t, got %+v, %v", wantOnline, items, err)
		}
		if !wantOnline && items[0].RunnerOfflineSince != f.host.record.SeenAt.Add(10*time.Second).UTC().Format(time.RFC3339) {
			t.Fatalf("expected the earlier timeout, got %+v", items[0])
		}
	}
	check(false)
	setTimeouts(30, 30)
	check(true)
	setTimeouts(10, 30)
	check(false)
	if err := f.scheduler.tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.active(100, registered).reason; got != "Waiting for a fresh report from the reserved host" {
		t.Fatalf("scheduler ignored shorter host timeout: %s", got)
	}
	f.host.record.SeenAt = f.now
	check(true)
}

func TestPilotRequiresFreshAgentAndMatchingResourceBudget(t *testing.T) {
	f := newFixture(t, demand(100, 1))
	f.host.record.Poll.Resources.Disks[0].FreeBytes = 1
	f.tick()
	f.host.record.Poll.Resources.Disks[0].FreeBytes = 100
	f.host.record.SeenAt = f.now.Add(-control.DefaultReportTimeout - time.Second)
	if err := f.scheduler.tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := f.scheduler.reservations(t.Context(), false)
	if err != nil || len(rows) != 0 {
		t.Fatalf("unsuitable host received a slot: %v, %v", rows, err)
	}
	f.tick()
	f.active(100, reserved)
}

func TestRestoredPilotRetainsActiveReservationsAndStartsPaused(t *testing.T) {
	f := newFixture(t, demand(100, 1), demand(200, 2))
	f.tick()
	r := f.active(100, reserved)
	f.tick()
	f.report(r.id, host.Prepared)
	f.tick()
	f.report(r.id, host.Running)
	f.remote.actual[r.id] = github.ActualJob{ID: 1, Repository: 101}
	f.remote.drop(1)
	f.tick()
	archive := filepath.Join(t.TempDir(), "pilot.tar.gz")
	if err := f.scheduler.Close(); err != nil {
		t.Fatal(err)
	}
	f.scheduler = nil
	keyPath := filepath.Join(t.TempDir(), "backup.key")
	if err := state.Keygen(filepath.Dir(f.db), keyPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RUNRS_BACKUP_KEY_FILE", keyPath)
	if err := state.Backup(t.Context(), filepath.Dir(f.db), archive); err != nil {
		t.Fatal(err)
	}
	restored := t.TempDir()
	if err := state.Restore(t.Context(), restored, archive); err != nil {
		t.Fatal(err)
	}
	f.db = filepath.Join(restored, "pilot.db")
	f.restart()
	operator, err := control.Open(t.Context(), filepath.Join(restored, "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer operator.Close()
	f.scheduler.SetOperator(operator)
	f.tick()
	running := f.active(100, registered)
	if running.id != r.id || running.actualJob != 1 || f.remote.creates != 1 {
		t.Fatal("restore duplicated or lost the active reservation")
	}
	f.report(r.id, host.Cleaned)
	f.tick()
	if pending, err := f.scheduler.reservations(t.Context(), false); err != nil || len(pending) != 0 {
		t.Fatalf("restored scheduler allocated a slot while paused: %v, %v", pending, err)
	}
	err = operator.Change(t.Context(), control.Audit{Actor: "test", Action: "resume"}, func(settings *control.Settings) error {
		settings.StartsPaused = false
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.tick()
	f.active(200, reserved)
}

func TestLoweredLimitsDoNotInterruptExistingRunner(t *testing.T) {
	f := newFixture(t, demand(100, 1), demand(200, 2))
	operator, err := control.Open(t.Context(), filepath.Join(filepath.Dir(f.db), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer operator.Close()
	f.scheduler.SetOperator(operator)
	f.tick()
	r := f.active(100, reserved)
	f.tick()
	f.report(r.id, host.Prepared)
	f.tick()
	f.report(r.id, host.Running)
	f.remote.actual[r.id] = github.ActualJob{ID: 1, Repository: 101}
	zero := 0
	err = operator.Change(t.Context(), control.Audit{Actor: "test", Action: "limit"}, func(settings *control.Settings) error {
		settings.Profiles = map[string]control.Limits{"general": {Parallel: &zero}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.tick()
	f.active(100, registered)
	if f.remote.creates != 1 || f.host.last.Action == host.Stop || f.host.last.Action == host.Cancel {
		t.Fatal("lowered limit interrupted the running job")
	}
	f.report(r.id, host.Cleaned)
	f.tick()
	if pending, err := f.scheduler.reservations(t.Context(), false); err != nil || len(pending) != 0 {
		t.Fatalf("new reservation exceeded the lowered limit: %v, %v", pending, err)
	}
}

func TestTwoGeneralAndOneAndroidRunnerOnOneHost(t *testing.T) {
	android := demand(100, 4)
	android.Profile = "android"
	f := newFixture(t, demand(100, 1), demand(100, 2), demand(200, 3), android, demand(200, 5))
	s := f.scheduler
	budget := Profile{Parallel: 5, CPUs: 1, MemoryBytes: 64, MinFreeBytes: 10}
	s.config.Profiles["general"], s.config.Profiles["android"] = budget, budget
	s.config.Hosts["linux"] = []string{"general", "android"}
	s.config.HostSlots = map[string]int{"linux": 3}
	s.config.ProfileSlots = map[string]map[string]int{"linux": {"general": 2, "android": 1}}
	report := f.host.record.Poll
	report.Resources.Profiles = s.config.Hosts["linux"]
	report.Resources.Parallel = 4
	report.Resources.ProfileSlots = map[string]int{"general": 3, "android": 2}
	for range 4 {
		f.tick()
	}
	active, err := s.reservations(t.Context(), false)
	if err != nil || len(active) != 3 || profileCount(active, "general") != 2 || profileCount(active, "android") != 1 {
		t.Fatalf("want two General and one Android, got %+v, %v", active, err)
	}
	for _, row := range active {
		if row.installation != 100 {
			t.Fatal("later General job overtook earlier jobs")
		}
		report.Statuses = append(report.Statuses, host.Status{ID: row.id, Profile: row.profile, Phase: host.Prepared})
	}
	f.tick()
	if f.host.starts != 3 {
		t.Fatalf("expected three distinct launches, got %d", f.host.starts)
	}
	s.config.ProfileSlots["linux"]["general"] = 3
	if err := s.reserve(t.Context(), f.host.record, demand(200, 5)); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.reservations(t.Context(), false); err != nil || len(rows) != 3 {
		t.Fatalf("host limit not enforced in transaction: %+v %v", rows, err)
	}
}

func TestGeneralAndAndroidShareHostWhileSecondAndroidWaits(t *testing.T) {
	general := demand(100, 1)
	android := demand(200, 2)
	android.Profile = "android"
	later := demand(100, 3)
	later.Profile = "android"
	f := newFixture(t, general, android, later)
	f.scheduler.config.Profiles["android"] = Profile{Parallel: 2, CPUs: 2, MemoryBytes: 80, MinFreeBytes: 50}
	f.scheduler.config.HostSlots = map[string]int{"linux": 2}
	f.scheduler.config.Hosts["linux"] = []string{"general", "android"}
	f.host.record.Poll.Resources.Profiles = []string{"general", "android"}
	f.host.record.Poll.Resources.Parallel = 1
	f.tick()
	g := f.active(100, reserved)
	f.tick()
	f.active(100, reserved) // Wait for the agent to confirm its new capacity.
	f.host.record.Poll.Resources.Parallel = 2
	f.tick()
	active, err := f.scheduler.reservations(t.Context(), false)
	if err != nil || len(active) != 2 {
		t.Fatalf("expected one reservation for each profile: %+v %v", active, err)
	}
	var a reservation
	for _, row := range active {
		if row.profile == "android" {
			a = row
		}
	}
	if a.installation != 200 || a.host != g.host {
		t.Fatalf("first Android job did not receive the second slot: %+v", a)
	}
	f.host.record.Poll.Statuses = []host.Status{
		{ID: g.id, Profile: "general", Phase: host.Prepared},
		{ID: a.id, Profile: "android", Phase: host.Prepared},
	}
	f.tick()
	if f.remote.creates != 2 {
		t.Fatalf("parallel profiles started %d registrations", f.remote.creates)
	}
	f.host.record.Poll.Statuses[0].Phase, f.host.record.Poll.Statuses[1].Phase = host.Running, host.Running
	f.tick()
	if f.remote.creates != 2 {
		t.Fatal("another Android job started while its profile was occupied")
	}
}

func TestMacRoutingRequiresAnAccountAndLeavesLinuxAvailable(t *testing.T) {
	unmapped, mapped, general := demand(100, 1), demand(200, 2), demand(100, 3)
	unmapped.Profile, mapped.Profile = "macos", "macos"
	f := newFixture(t, unmapped, mapped, general)
	s := f.scheduler
	s.config.Profiles["macos"] = Profile{Parallel: 2, CPUs: 1, MemoryBytes: 64, MinFreeBytes: 50}
	s.config.Hosts["mac"] = []string{"macos"}
	s.config.Hosts["linux"] = []string{"general", "macos"}
	f.host.record.Poll.Resources.Profiles = []string{"general", "macos"}
	mac := host.HostRecord{Name: "mac", Enrollment: "enrolled", Generation: 1, SeenAt: f.now, Poll: &host.Poll{
		Version: host.Version, Resources: host.Resources{OS: "darwin", Arch: "arm64", CPUs: 4, TotalRAM: 512, FreeRAM: 512,
			WorkRoot: "/work", Profiles: []string{"macos"}, Installations: []int64{200}, Parallel: 1,
			Disks: []host.Disk{{Path: "/work", FreeBytes: 100}},
		},
	}}
	queue := []github.Demand{unmapped, mapped, general}
	hosts := []host.HostRecord{f.host.record, mac}
	pool := []reservation{{id: "pool-job", host: "vm:linux", profile: "vm-small"}}
	s.config.MacInstallations = map[string][]int64{"mac": {100}}
	if _, _, ok := s.selectJob(queue[:2], pool, hosts); ok {
		t.Fatal("accepted account missing from local or controller configuration")
	}
	s.config.MacInstallations["mac"] = []int64{200}
	mac.Poll.Statuses = []host.Status{{ID: "old", Phase: host.Exited, Reason: "cleanup not confirmed"}}
	if job, agent, ok := s.selectJob(queue, pool, hosts); !ok || job != general || agent.Name != "linux" {
		t.Fatal("cleanup lock must only block the affected host")
	}
	mac.Poll.Statuses = nil
	job, agent, ok := s.selectJob(queue, pool, hosts)
	if !ok || job != mapped || agent.Name != mac.Name {
		t.Fatalf("expected the Mac to take the first job with a local account: %+v on %s", job, agent.Name)
	}
	active := []reservation{{id: "active-mac", host: mac.Name, profile: "macos", installation: mapped.Installation}}
	if job, agent, ok := s.selectJob(queue, append(active, pool...), hosts); !ok || job != general || agent.Name != "linux" {
		t.Fatal("expected a Linux job alongside Mac and pool jobs")
	}
	if s.hostHasRoom(mac, "macos", active, "", s.policy) {
		t.Fatal("an occupied Mac exposed another slot")
	}
	mac.Poll.Resources.ToolchainError = "Xcode unavailable"
	job, agent, ok = s.selectJob(queue, nil, hosts)
	if !ok || job != general || agent.Name != f.host.record.Name {
		t.Fatal("unavailable Mac prevented an independent Linux job")
	}
	mac.Poll.Resources.ToolchainError = ""
	mac.SeenAt = f.now.Add(-control.DefaultReportTimeout - time.Second)
	if mac.ReportFresh(s.now(), s.policy.HostTimeout()) {
		t.Fatal("offline Mac qualified for a new job")
	}
	mac.SeenAt = f.now
	if !mac.ReportFresh(s.now(), s.policy.HostTimeout()) || !s.fits(mac, mapped.Profile, mapped.Installation, s.policy) {
		t.Fatal("fresh Mac could not take new work after reconnect")
	}
}

type testFixture struct {
	t         *testing.T
	now       time.Time
	db        string
	scheduler *Scheduler
	remote    *testGitHub
	host      *testHost
}

func newFixture(t *testing.T, queue ...github.Demand) *testFixture {
	t.Helper()
	f := &testFixture{t: t, now: time.Now(), db: filepath.Join(t.TempDir(), "pilot.db"),
		remote: &testGitHub{queue: queue, gone: map[int64]bool{}, runners: map[string]github.Runner{}, actual: map[string]github.ActualJob{}},
		host: &testHost{record: host.HostRecord{Name: "linux", Enrollment: "enrolled", Generation: 1,
			Poll: &host.Poll{Version: host.Version, Resources: host.Resources{
				OS: "linux", CPUs: 4, FreeRAM: 512, DockerRoot: "/docker", Disks: []host.Disk{{Path: "/docker", FreeBytes: 100}},
				Profiles: []string{"general"},
			}}}},
	}
	f.restart()
	t.Cleanup(func() { _ = f.scheduler.Close() })
	return f
}

func (f *testFixture) restart() {
	f.t.Helper()
	if f.scheduler != nil {
		if err := f.scheduler.Close(); err != nil {
			f.t.Fatal(err)
		}
	}
	f.host.last = host.Assignment{}
	config := Config{Installations: []int64{100, 200}, Hosts: map[string][]string{"linux": {"general"}},
		Profiles: map[string]Profile{"general": {Parallel: 1, CPUs: 1, MemoryBytes: 64, MinFreeBytes: 50}}}
	s, err := open(f.t.Context(), f.db, config, f.remote, f.host, f.host, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		f.t.Fatal(err)
	}
	s.now = func() time.Time { return f.now }
	f.scheduler = s
}

func (f *testFixture) tick() {
	f.t.Helper()
	f.host.record.SeenAt = f.now
	if err := f.scheduler.tick(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *testFixture) active(install int64, want phase) reservation {
	f.t.Helper()
	rows, err := f.scheduler.reservations(f.t.Context(), false)
	if err != nil || len(rows) != 1 || rows[0].installation != install || rows[0].phase != want {
		f.t.Fatalf("want one reservation for %d in %s, got %+v and %v", install, want, rows, err)
	}
	return rows[0]
}

func (f *testFixture) command(id, action string) {
	f.t.Helper()
	if f.host.last.ID != id || f.host.last.Action != action {
		f.t.Fatalf("expected %s command for %s, got %+v", action, id, f.host.last)
	}
}

func (f *testFixture) report(id, phase string) {
	f.host.record.Poll.Statuses = []host.Status{{ID: id, Profile: "general", Phase: phase}}
}

func demand(install, job int64) github.Demand {
	names := map[int64]string{100: "alpha", 200: "bravo"}
	return github.Demand{Installation: install, Repository: install + 1, Job: job, Organization: names[install], Profile: "general", QueuedAt: job}
}

type testHost struct {
	record       host.HostRecord
	last         host.Assignment
	starts       int
	updateStatus string
}

func (h *testHost) UpdateStatus(host.HostRecord) string { return h.updateStatus }

func (h *testHost) List(context.Context) ([]host.HostRecord, error) {
	return []host.HostRecord{h.record}, nil
}

func (h *testHost) Command(_ context.Context, _ string, _ int64, command host.Assignment) error {
	h.last = command
	if command.Action == host.Start {
		h.starts++
	}
	return nil
}

func (h *testHost) Clear(_, id string) {
	if h.last.ID == id {
		h.last = host.Assignment{}
	}
}

type testGitHub struct {
	queue                     []github.Demand
	gone                      map[int64]bool
	runners                   map[string]github.Runner
	actual                    map[string]github.ActualJob
	checked                   []int64
	dropOnCreate              int64
	creates, deleted, drained int
	loseResponse, busy        bool
}

func (g *testGitHub) Queue(context.Context) ([]github.Demand, error) {
	return slices.Clone(g.queue), nil
}
func (g *testGitHub) drop(id int64) {
	g.queue = slices.DeleteFunc(g.queue, func(j github.Demand) bool { return j.Job == id })
}

func (g *testGitHub) Recheck(_ context.Context, job github.Demand) (bool, error) {
	g.checked = append(g.checked, job.Job)
	if g.gone[job.Job] {
		g.drop(job.Job)
		return false, nil
	}
	return true, nil
}

func (g *testGitHub) Assigned(_ context.Context, _, id int64) (github.ActualJob, error) {
	for name, runner := range g.runners {
		if runner.ID == id {
			return g.actual[name], nil
		}
	}
	return github.ActualJob{}, nil
}

func (g *testGitHub) VerifyGroup(context.Context, int64) error { return nil }
func (g *testGitHub) Create(_ context.Context, _ int64, name, _ string) (github.Registration, error) {
	g.creates++
	runner := github.Runner{ID: int64(g.creates), Name: name, Labels: []struct{ Name string }{{"rr-general"}}}
	g.runners[name] = runner
	if g.loseResponse {
		g.loseResponse = false
		return github.Registration{}, errors.New("connection dropped after GitHub registered runner")
	}
	if g.dropOnCreate != 0 {
		g.drop(g.dropOnCreate)
	}
	return github.Registration{Runner: runner, JIT: "dGVzdA=="}, nil
}

func (g *testGitHub) Find(_ context.Context, _ int64, name string) (github.Runner, error) {
	return g.runners[name], nil
}
func (g *testGitHub) Runner(_ context.Context, _, _ int64, name string) (github.Runner, error) {
	r := g.runners[name]
	r.Busy = g.busy
	return r, nil
}
func (g *testGitHub) Drain(_ context.Context, _, id int64) error {
	for name, runner := range g.runners {
		if runner.ID == id {
			runner.Labels = nil
			g.runners[name] = runner
			g.drained++
		}
	}
	return nil
}
func (g *testGitHub) Delete(_ context.Context, _, id int64) error {
	for name, runner := range g.runners {
		if runner.ID == id {
			delete(g.runners, name)
			g.deleted++
		}
	}
	return nil
}
