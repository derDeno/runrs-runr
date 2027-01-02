//go:build linux || darwin

package host

import (
	"context"
	"encoding/base64"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMacXcodeComponent(t *testing.T) {
	const app = "/Applications/Xcode.app"
	const developer = app + "/Contents/Developer"
	for _, path := range []string{app, app + "/Contents", developer} {
		if !macXcodeComponent(developer, path) {
			t.Errorf("expected Xcode component %s", path)
		}
	}
	for _, path := range []string{"/", "/Applications", app + "/other", "/opt/runrs-runr/agent"} {
		if macXcodeComponent(developer, path) {
			t.Errorf("unexpected Xcode component %s", path)
		}
	}
	for _, path := range []string{"/Users/ci/Xcode.app", "/Applications/Other/Xcode.app", "/Applications/tools"} {
		if macXcodeComponent(path+"/Contents/Developer", path) {
			t.Errorf("unexpected admin-owned tool path %s", path)
		}
	}
}

func TestNativeToolCredentials(t *testing.T) {
	account := nativeAccount{UID: 60831, GID: 60832, Name: "fixture-ci"}
	const developer = "/Applications/Xcode.app/Contents/Developer"
	cmd := account.toolCommand(t.Context(), "/tmp", developer, "/bin/sh", "-ec",
		`test "$HOME" = "$CFFIXED_USER_HOME" && test "$TMPDIR" = "$HOME"
		printf '%s,%s,%s,%s' "$(id -u)" "$(id -G)" "$USER" "$DEVELOPER_DIR"`)
	cred := cmd.SysProcAttr.Credential
	if cred.Uid != account.UID || cred.Gid != account.GID || !slices.Equal(cred.Groups, []uint32{account.GID}) {
		t.Fatal("Xcode checks must use the dedicated CI account and its primary group")
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 && os.Getenv("RUNRS_RUNR_TEST_NATIVE") != "" {
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "60831,60832,fixture-ci,"+developer {
			t.Fatalf("unexpected tool environment: %s (%v)", out, err)
		}
	}
}

func TestNativeHelperProcess(t *testing.T) {
	separator := slices.Index(os.Args, "--")
	if separator < 0 {
		return
	}
	flags := flag.NewFlagSet("native fixture", flag.ContinueOnError)
	data := flags.String("data", "", "")
	id := flags.String("native-job", "", "")
	if err := flags.Parse(os.Args[separator+1:]); err != nil {
		t.Fatal(err)
	}
	if err := RunNativeWorker(*data, *id); err != nil {
		t.Fatal(err)
	}
}

func TestNativeWorkerLifecycle(t *testing.T) {
	if os.Getenv("RUNRS_RUNR_TEST_NATIVE") == "" || runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("run the process fixture as root in an isolated Linux test container")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	base, err := os.MkdirTemp("/tmp", "rr-native-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	if err := os.Chmod(base, 0711); err != nil {
		t.Fatal(err)
	}
	data, work := filepath.Join(base, "agent"), filepath.Join(base, "work")
	runner, flutter := filepath.Join(base, "runner-template"), filepath.Join(base, "flutter-template")
	for _, dir := range []string{data, work, filepath.Join(runner, "bin"), flutter} {
		if err := os.MkdirAll(dir, 0711); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(work, 0711); err != nil {
		t.Fatal(err)
	}
	body := `#!/bin/sh
set -eu
test "$HOME" = "$CFFIXED_USER_HOME"
test "$DEVELOPER_DIR" = '/opt/fixture Xcode'
test ! -e "$RUNRS_RUNR_KEYCHAIN"
test ! -e "$RUNRS_RUNR_DERIVED_DATA/stale"
touch "$RUNRS_RUNR_KEYCHAIN" "$RUNRS_RUNR_DERIVED_DATA/stale"
case "$(printf '%s' "$ACTIONS_RUNNER_INPUT_JITCONFIG" | base64 -d)" in
  fixture-stop)
    test "$(id -u)" = 60831
    printf 'first\n' >>"$PUB_CACHE/hosted/cache-marker"
    printf 'swift\n' >"$RUNRS_RUNR_SWIFT_PACKAGES/cache-marker"
    setsid sleep 120 </dev/null >/dev/null 2>&1 &
    echo "$!" >"$HOME/escaped-child"
    touch "$TMPDIR/ready"
    while :; do sleep 1; done ;;
  fixture-reuse)
    test "$(id -u)" = 60831
    test "$(cat "$PUB_CACHE/hosted/cache-marker")" = first
    test "$(cat "$RUNRS_RUNR_SWIFT_PACKAGES/cache-marker")" = swift ;;
  fixture-other)
    test "$(id -u)" = 60832
    test ! -e "$PUB_CACHE/hosted/cache-marker"
    test ! -e "$RUNRS_RUNR_SWIFT_PACKAGES/cache-marker" ;;
  *) exit 99 ;;
esac
`
	if err := os.WriteFile(filepath.Join(runner, "bin", "Runner.Listener"), []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	newEngine := func() *nativeEngine {
		return &nativeEngine{data: data, work: work, program: []string{os.Args[0], "-test.run=^TestNativeHelperProcess$", "--"},
			accounts: map[int64]nativeAccount{10: {60831, 60831, "ci-one"}, 20: {60832, 60832, "ci-two"}},
			template: nativeJob{Runner: runner, DeveloperDir: "/opt/fixture Xcode", Flutter: flutter}}
	}
	backend := newEngine()
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 4*time.Second)
		defer done()
		for _, user := range backend.accounts {
			_ = stopNativeAccount(cleanup, user)
		}
	})
	profiles := map[string]Profile{"macos": {CPUs: 1, MemoryBytes: 10, MinFreeBytes: 10, CacheKind: "macos", CacheVersion: "fixture"}}
	dbPath := filepath.Join(data, "tasks.db")
	e, err := openExecutor(ctx, dbPath, backend, profiles)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.db.Close() }()
	snapshot := Resources{OS: "darwin", CPUs: 4, TotalRAM: 100, FreeRAM: 100, WorkRoot: work,
		Disks: []Disk{{Path: work, FreeBytes: 100}}, Profiles: []string{"macos"}, Installations: []int64{10, 20}}
	accept := func(a Assignment) {
		t.Helper()
		if err := e.accept(ctx, a, snapshot, work); err != nil {
			t.Fatal(err)
		}
	}
	observe := func(id, phase string) Status {
		t.Helper()
		for ctx.Err() == nil {
			states, err := e.statuses(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range states {
				if s.ID == id && s.Phase == phase {
					return s
				}
			}
			if err := e.observe(ctx, states); err != nil {
				t.Fatal(err)
			}
			if err := e.cleanup(ctx, states); err != nil {
				t.Fatal(err)
			}
			pause(ctx, 40*time.Millisecond)
		}
		t.Fatalf("%s did not reach phase %s", id, phase)
		return Status{}
	}
	start := func(a Assignment, jit string) {
		a.Action = Prepare
		accept(a)
		a.Action, a.JIT = Start, base64.StdEncoding.EncodeToString([]byte(jit))
		accept(a)
	}
	first := Assignment{ID: "first", Profile: "macos", InstallationID: 10}
	start(first, "fixture-stop")
	observe(first.ID, Running)
	firstWork := filepath.Join(work, "jobs", first.ID)
	for ctx.Err() == nil {
		if _, err := os.Stat(filepath.Join(firstWork, "tmp", "ready")); err == nil {
			break
		}
		pause(ctx, 40*time.Millisecond)
	}
	if err := ctx.Err(); err != nil {
		t.Fatal(err)
	}
	if err := e.db.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = openExecutor(ctx, dbPath, newEngine(), profiles)
	if err != nil {
		t.Fatal(err)
	}
	first.Action, first.JIT = Start, base64.StdEncoding.EncodeToString([]byte("duplicate-should-never-run"))
	accept(first)
	observe(first.ID, Running)
	first.Action, first.JIT = Stop, ""
	accept(first)
	if got := observe(first.ID, Exited).ExitCode; got == nil || *got != 143 {
		t.Fatalf("unexpected cancellation exit %v", got)
	}
	observe(first.ID, Cleaned)
	if _, err := os.Stat(firstWork); !os.IsNotExist(err) {
		t.Fatalf("job home, keychain and derived data remained: %v", err)
	}
	if busy, err := nativeAccountBusy(ctx, backend.accounts[10]); err != nil || busy {
		t.Fatalf("CI account retained live descendants: busy=%v err=%v", busy, err)
	}
	for _, job := range []struct {
		id, jit string
		account int64
	}{{"second", "fixture-reuse", 10}, {"third", "fixture-other", 20}} {
		start(Assignment{ID: job.id, Profile: "macos", InstallationID: job.account}, job.jit)
		if got := observe(job.id, Exited).ExitCode; got == nil || *got != 0 {
			t.Fatalf("%s returned %v", job.id, got)
		}
		observe(job.id, Cleaned)
	}
	abandoned := Assignment{ID: "abandoned", Profile: "macos", InstallationID: 10, Action: Prepare}
	accept(abandoned)
	profile := profiles[abandoned.Profile]
	profile.sandbox = cacheKey(abandoned, profile)
	if _, err := backend.Create(ctx, abandoned.ID, profile); err != nil {
		t.Fatal(err)
	}
	if err := e.set(ctx, Status{ID: abandoned.ID, Profile: abandoned.Profile, Phase: Starting}); err != nil {
		t.Fatal(err)
	}
	observe(abandoned.ID, Cleaned)
}

func TestMacAvailableRAMFromVMStat(t *testing.T) {
	raw := "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free:       100.\nPages active: 300.\nPages inactive: 80.\nPages speculative: 20.\nPages wired down: 100.\n"
	if got := macAvailableRAM(raw, 16384); got != 200*16384 {
		t.Fatalf("available RAM: %d", got)
	}
}

func TestNativeCleanupRequiresKnownWorkspaceAndAccount(t *testing.T) {
	ctx := t.Context()
	a := nativeAccount{UID: 60831, GID: 60831, Name: "fixture-ci"}
	current := a
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n := nativeEngine{data: filepath.Join(base, "data"), work: filepath.Join(base, "work"), accounts: map[int64]nativeAccount{10: a}, lookup: func(string) (nativeAccount, error) { return current, nil }}
	p := Profile{CacheKind: "macos", CacheVersion: "fixture"}
	p.sandbox = cacheKey(Assignment{InstallationID: 10, Profile: "macos"}, p)
	if _, err := n.Create(ctx, "first", p); err != nil {
		t.Fatal(err)
	}
	statuses := []Status{{ID: "first", Phase: Starting}}
	if !n.workspaceReady(statuses) || n.workspaceReady(nil) {
		t.Fatal("expected only the tracked job to be accepted")
	}
	current.UID++
	if n.workspaceReady(statuses) || n.Clean(ctx, "first") == nil {
		t.Fatal("accepted a reassigned CI account")
	}
	if _, err := readNativeJob(n.data, "first"); err != nil {
		t.Fatal(err)
	}
	current = a
	if err := n.Clean(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(n.work, "jobs", "old", "home", "Library", "Keychains", "runrs-runr.keychain-db")
	if err := os.MkdirAll(filepath.Dir(key), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if n.workspaceReady(nil) || n.Clean(ctx, "old") == nil {
		t.Fatal("untracked workspace considered clean")
	}
	if _, err := n.Create(ctx, "second", p); err == nil {
		t.Fatal("allowed another job")
	}
	if _, err := os.Stat(key); err != nil {
		t.Fatal("removed unverified data")
	}
}
