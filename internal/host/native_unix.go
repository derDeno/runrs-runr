//go:build linux || darwin

package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type nativeAccount struct {
	UID, GID uint32
	Name     string
}

// Only the app bundle itself may have an admin owner. The surrounding
// directories and every path used by privileged code retain the root check.
func macXcodeComponent(developer, current string) bool {
	app, ok := strings.CutSuffix(developer, "/Contents/Developer")
	return ok && filepath.Dir(app) == "/Applications" && strings.HasSuffix(app, ".app") &&
		(current == app || current == app+"/Contents" || current == developer)
}

func (a nativeAccount) credentials() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Credential: &syscall.Credential{
		Uid: a.UID, Gid: a.GID, Groups: []uint32{a.GID},
	}}
}

// Xcode can be installed by an administrator. Never run its tools as root.
func (a nativeAccount) toolCommand(ctx context.Context, home, developer, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.SysProcAttr = a.credentials()
	cmd.Dir = home
	cmd.Env = []string{
		"HOME=" + home, "CFFIXED_USER_HOME=" + home, "TMPDIR=" + home,
		"USER=" + a.Name, "LOGNAME=" + a.Name, "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "DEVELOPER_DIR=" + developer,
	}
	return cmd
}

type nativeJob struct {
	Work, Runner, DeveloperDir, Flutter string
	Scope, ProfileHash                  string
	Account                             nativeAccount
	ExtraPath                           []string
}

type nativeEngine struct {
	data, work     string
	program        []string
	accounts       map[int64]nativeAccount
	lookup         func(string) (nativeAccount, error)
	template       nativeJob
	probed         time.Time
	toolchains     map[string]string
	toolchainError string
	runnerVersion  string
}

func nativeState(data, id string) string { return filepath.Join(data, "native-jobs", id) }

func readNativeJob(data, id string) (nativeJob, error) {
	var job nativeJob
	if !identifier.MatchString(id) {
		return job, errors.New("invalid native assignment ID")
	}
	state := nativeState(data, id)
	path := filepath.Join(state, "job.json")
	for _, entry := range []string{filepath.Dir(state), state, path} {
		var st unix.Stat_t
		if err := unix.Lstat(entry, &st); errors.Is(err, os.ErrNotExist) {
			return job, errMissing
		} else if err != nil {
			return job, err
		}
		kind := uint32(unix.S_IFDIR)
		if entry == path {
			kind = unix.S_IFREG
		}
		if uint32(st.Mode)&unix.S_IFMT != kind || st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 {
			return job, errors.New("unsafe native job record")
		}
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return job, errMissing
	}
	if err != nil {
		return job, err
	}
	if err := json.Unmarshal(raw, &job); err != nil {
		return job, err
	}
	if !cacheName.MatchString(job.Scope) || !filepath.IsAbs(job.Work) || job.Account.UID < 501 || job.Account.GID == 0 {
		return job, errors.New("invalid native job record")
	}
	return job, nil
}

// A saved UID is not sufficient authority to stop processes after a
// configuration change or account reassignment.
func (n *nativeEngine) owns(job nativeJob) bool {
	installation, _, ok := strings.Cut(strings.TrimPrefix(job.Scope, "i"), "-macos-")
	number, err := strconv.ParseInt(installation, 10, 64)
	account, configured := n.accounts[number]
	if !ok || err != nil || !configured || account != job.Account || job.Work != n.work {
		return false
	}
	if n.lookup != nil {
		actual, err := n.lookup(account.Name)
		return err == nil && actual == account
	}
	return true
}

// Orphaned work, including a keychain in a previous job home, blocks the
// machine. Never infer ownership from a directory name or remove it here.
func (n *nativeEngine) workspaceReady(statuses []Status) bool {
	active := map[string]bool{}
	for _, s := range statuses {
		if s.Phase != Cleaned && s.Phase != Rejected {
			active[s.ID] = true
		}
	}
	for _, base := range []string{filepath.Join(n.work, "jobs"), filepath.Join(n.data, "native-jobs")} {
		var info unix.Stat_t
		err := unix.Lstat(base, &info)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || info.Mode&unix.S_IFMT != unix.S_IFDIR || info.Uid != uint32(os.Geteuid()) || info.Mode&0022 != 0 {
			return false
		}
		entries, err := os.ReadDir(base)
		if err != nil {
			return false
		}
		for _, entry := range entries {
			if !entry.IsDir() || !active[entry.Name()] {
				return false
			}
			job, err := readNativeJob(n.data, entry.Name())
			if err != nil || !n.owns(job) {
				return false
			}
		}
	}
	return true
}

func (n *nativeEngine) Create(ctx context.Context, id string, profile Profile) (container, error) {
	if !identifier.MatchString(id) || !cacheName.MatchString(profile.sandbox) || profile.CacheKind != "macos" {
		return container{}, errors.New("invalid native job scope")
	}
	installation, _, _ := strings.Cut(strings.TrimPrefix(profile.sandbox, "i"), "-")
	number, err := strconv.ParseInt(installation, 10, 64)
	account, ok := n.accounts[number]
	if !ok || err != nil {
		return container{}, errors.New("installation account is unavailable")
	}
	job := n.template
	job.Account, job.Work, job.Scope, job.ProfileHash = account, n.work, profile.sandbox, profileHash(profile)
	if !n.owns(job) || !n.workspaceReady(nil) {
		return container{}, errors.New(nativeCleanupPending)
	}
	state := nativeState(n.data, id)
	if err := os.MkdirAll(filepath.Dir(state), 0700); err != nil {
		return container{}, err
	}
	if err := os.Mkdir(state, 0700); err != nil {
		return container{}, err
	}
	raw, err := json.Marshal(job)
	if err != nil {
		return container{}, err
	}
	if err := atomicWrite(filepath.Join(state, "job.json"), raw); err != nil {
		return container{}, err
	}
	return n.Inspect(ctx, id)
}

func (n *nativeEngine) Inspect(_ context.Context, id string) (container, error) {
	job, err := readNativeJob(n.data, id)
	if err != nil {
		return container{}, err
	}
	item := container{ID: id, ProfileHash: job.ProfileHash, State: "created"}
	state := nativeState(n.data, id)
	lock, err := nativeLock(state)
	if errors.Is(err, unix.EWOULDBLOCK) {
		item.State = "running"
		return item, nil
	}
	if err != nil {
		return item, err
	}
	defer lock.Close()
	result, err := os.ReadFile(filepath.Join(state, "exit"))
	if err == nil {
		item.State = "exited"
		item.ExitCode, err = strconv.Atoi(string(result))
		return item, err
	}
	if !errors.Is(err, os.ErrNotExist) {
		return item, err
	}
	if _, err := os.Stat(filepath.Join(state, "started")); !errors.Is(err, os.ErrNotExist) {
		// A worker without a live lock or exit record was interrupted.
		item.State, item.ExitCode = "exited", 255
		return item, err
	}
	return item, nil
}

func nativeLock(state string) (*os.File, error) {
	lock, err := os.OpenFile(filepath.Join(state, "worker.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = lock.Close()
		return nil, err
	}
	return lock, nil
}

func (n *nativeEngine) Start(item container, jit string) error {
	if item.State != "created" || !identifier.MatchString(item.ID) || jit == "" {
		return errors.New("native job was not prepared")
	}
	job, err := readNativeJob(n.data, item.ID)
	if err != nil || !n.owns(job) {
		return errors.New("native account or work root changed")
	}
	state := nativeState(n.data, item.ID)
	lock, err := nativeLock(state)
	if err != nil {
		return err
	}
	defer lock.Close()
	marker := filepath.Join(state, "started")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		return errors.New("native job already has a start record")
	}
	if err := atomicWrite(marker, nil); err != nil {
		return err
	}
	args := append(append([]string{}, n.program[1:]...), "-data", n.data, "-native-job", item.ID)
	worker := exec.Command(n.program[0], args...)
	worker.Stdin, worker.Stderr = strings.NewReader(jit), os.Stderr
	// The inherited descriptor keeps the lock held across agent restarts.
	worker.ExtraFiles = []*os.File{lock}
	worker.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := worker.Start(); err != nil {
		return err
	}
	go func() { _ = worker.Wait() }()
	return nil
}

func (n *nativeEngine) Stop(_ context.Context, item container) error {
	if !identifier.MatchString(item.ID) {
		return errors.New("invalid native assignment ID")
	}
	return atomicWrite(filepath.Join(nativeState(n.data, item.ID), "stop"), nil)
}

func (n *nativeEngine) recordInterruptedStart(id string) error {
	// The native worker acquires the lock and records its intent before it can
	// launch. An inspected job still in the created state never launched.
	return atomicWrite(filepath.Join(nativeState(n.data, id), "exit"), []byte("255"))
}

func (n *nativeEngine) Remove(ctx context.Context, item container) error {
	return n.Clean(ctx, item.ID)
}

func (n *nativeEngine) Clean(ctx context.Context, id string) error {
	item, err := n.Inspect(ctx, id)
	if errors.Is(err, errMissing) {
		// A canceled preparation may have no worker. After an interrupted
		// cleanup, require both roots to be clear and all CI accounts idle.
		if !n.workspaceReady(nil) {
			return errors.New(nativeCleanupPending)
		}
		for _, a := range n.accounts {
			if busy, e := nativeAccountBusy(ctx, a); e != nil || busy {
				return errors.New(nativeCleanupPending)
			}
		}
		return nil
	}
	if err != nil || item.State == "running" {
		return errors.New("native worker cleanup requires a stopped job")
	}
	job, err := readNativeJob(n.data, id)
	if err != nil {
		return err
	}
	if !n.workspaceReady([]Status{{ID: id, Phase: Exited}}) || !n.owns(job) {
		return errors.New(nativeCleanupPending)
	}
	marker, ownerErr := os.Lstat(filepath.Join(nativeState(n.data, id), "owns-account"))
	if ownerErr != nil && !errors.Is(ownerErr, os.ErrNotExist) {
		return ownerErr
	}
	if ownerErr == nil {
		if !marker.Mode().IsRegular() {
			return errors.New(nativeCleanupPending)
		}
		if err := stopNativeAccount(ctx, job.Account); err != nil {
			return err
		}
	}
	if ownerErr != nil {
		if _, err := os.Lstat(filepath.Join(job.Work, "jobs", id)); !errors.Is(err, os.ErrNotExist) {
			return errors.New(nativeCleanupPending)
		}
	}
	if err := removeChild(filepath.Join(job.Work, "jobs"), id); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(job.Work, "jobs", id)); !errors.Is(err, os.ErrNotExist) {
		return errors.New(nativeCleanupPending)
	}
	return removeChild(filepath.Join(n.data, "native-jobs"), id)
}

func stopNativeAccount(ctx context.Context, account nativeAccount) error {
	// These UIDs belong exclusively to runrs-runr and are never shared
	// between installations. Include descendants that left the process group.
	uid := strconv.FormatUint(uint64(account.UID), 10)
	for _, signal := range []string{"-TERM", "-KILL"} {
		err := exec.CommandContext(ctx, "/usr/bin/pkill", signal, "-U", uid).Run()
		if nativeExitCode(err) == 1 {
			break
		}
		if err != nil {
			return errors.New("could not stop processes for the CI account")
		}
		if !pause(ctx, 200*time.Millisecond) {
			return ctx.Err()
		}
	}
	busy, err := nativeAccountBusy(ctx, account)
	if err != nil || busy {
		return errors.New("CI account still has processes after cleanup")
	}
	return nil
}

func nativeAccountBusy(ctx context.Context, account nativeAccount) (bool, error) {
	uid := strconv.FormatUint(uint64(account.UID), 10)
	ids, err := exec.CommandContext(ctx, "/usr/bin/pgrep", "-U", uid).Output()
	if nativeExitCode(err) == 1 {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, id := range strings.Fields(string(ids)) {
		status, err := exec.CommandContext(ctx, "/bin/ps", "-p", id, "-o", "stat=").Output()
		if nativeExitCode(err) == 1 {
			continue
		}
		if err != nil {
			return false, err
		}
		if !strings.HasPrefix(strings.TrimSpace(string(status)), "Z") {
			return true, nil
		}
	}
	return false, nil
}

func nativeExitCode(err error) int {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		return exit.ExitCode()
	default:
		return 125
	}
}

func RunNativeWorker(data, id string) error {
	if os.Geteuid() != 0 || !filepath.IsAbs(data) {
		return errors.New("native worker needs protected host state")
	}
	// The agent passes the already locked descriptor as file descriptor 3.
	var inherited unix.Stat_t
	state := nativeState(data, id)
	var expected unix.Stat_t
	if !identifier.MatchString(id) || unix.Fstat(3, &inherited) != nil || unix.Stat(filepath.Join(state, "worker.lock"), &expected) != nil ||
		inherited.Ino != expected.Ino || inherited.Dev != expected.Dev {
		return errors.New("native worker is missing the assignment lock")
	}
	lock := os.NewFile(3, "native worker lock")
	defer lock.Close()
	unix.CloseOnExec(3)
	job, err := readNativeJob(data, id)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go watchNativeStop(ctx, cancel, filepath.Join(state, "stop"))
	jit, err := io.ReadAll(io.LimitReader(os.Stdin, (64<<10)+1))
	if err == nil && (len(jit) == 0 || len(jit) > 64<<10 || containsNewline(string(jit))) {
		err = errors.New("native worker got invalid JIT input")
	}
	exitCode := 125
	if err == nil {
		exitCode, err = job.run(ctx, state, id, string(jit))
	}
	return errors.Join(err, atomicWrite(filepath.Join(state, "exit"), []byte(strconv.Itoa(exitCode))))
}

func watchNativeStop(ctx context.Context, cancel context.CancelFunc, path string) {
	for ctx.Err() == nil {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			cancel()
			return
		}
		if !pause(ctx, 200*time.Millisecond) {
			return
		}
	}
}

func (job nativeJob) run(ctx context.Context, state, id, jit string) (int, error) {
	busy, err := nativeAccountBusy(ctx, job.Account)
	if err != nil || busy {
		return 125, errors.New("CI account must be idle before receiving a native job")
	}
	if err := atomicWrite(filepath.Join(state, "owns-account"), nil); err != nil {
		return 125, err
	}
	root, err := job.prepare(ctx, id)
	if err != nil {
		return 125, err
	}
	if ctx.Err() != nil {
		return 143, nil
	}
	home := filepath.Join(root, "home")
	runner := filepath.Join(root, "runner")
	command := exec.Command(filepath.Join(runner, "bin", "Runner.Listener"), "run")
	command.Dir = runner
	command.Env = append(job.environment(root, home), "ACTIONS_RUNNER_INPUT_JITCONFIG="+jit)
	command.SysProcAttr = job.Account.credentials()
	if err := command.Start(); err != nil {
		return 125, errors.New("could not start the native runner")
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	select {
	case err := <-done:
		return nativeExitCode(err), nil
	case <-ctx.Done():
		_ = command.Process.Signal(syscall.SIGTERM)
		timer := time.NewTimer(4 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			_ = command.Process.Kill()
			<-done
		}
		return 143, nil
	}
}

func (job nativeJob) environment(root, home string) []string {
	path := append([]string{filepath.Join(root, "flutter", "bin"), "/usr/bin", "/bin", "/usr/sbin", "/sbin"}, job.ExtraPath...)
	return []string{
		"PATH=" + strings.Join(path, ":"), "HOME=" + home, "CFFIXED_USER_HOME=" + home,
		"USER=" + job.Account.Name, "LOGNAME=" + job.Account.Name, "LANG=en_US.UTF-8", "CI=true",
		"TMPDIR=" + filepath.Join(root, "tmp"), "DEVELOPER_DIR=" + job.DeveloperDir, "FLUTTER_SUPPRESS_ANALYTICS=true",
		"PUB_CACHE=" + filepath.Join(home, ".pub-cache"),
		"RUNRS_RUNR_KEYCHAIN=" + filepath.Join(home, "Library", "Keychains", "runrs-runr.keychain-db"),
		"RUNRS_RUNR_DERIVED_DATA=" + filepath.Join(home, "Library", "Developer", "Xcode", "DerivedData"),
		"RUNRS_RUNR_SWIFT_PACKAGES=" + filepath.Join(job.Work, "caches", job.Scope, "swift-packages"),
	}
}

func (job nativeJob) prepare(ctx context.Context, id string) (string, error) {
	root := filepath.Join(job.Work, "jobs", id)
	scope := filepath.Join(job.Work, "caches", job.Scope)
	for _, dir := range []string{filepath.Dir(root), root, filepath.Dir(scope), scope} {
		if err := os.Mkdir(dir, 0711); err == nil {
			// launchd supplies umask 077. Keep contents private and allow traversal.
			if err := os.Chmod(dir, 0711); err != nil {
				return "", err
			}
		} else if dir == root || !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		var stat unix.Stat_t
		if err := unix.Lstat(dir, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Uid != 0 || stat.Mode&0022 != 0 {
			return "", errors.New("native workspace or cache parent is unsafe")
		}
	}
	for _, tool := range []struct{ source, name string }{{job.Runner, "runner"}, {job.Flutter, "flutter"}} {
		if err := job.copyTool(ctx, tool.source, filepath.Join(root, tool.name)); err != nil {
			return "", err
		}
	}
	home := filepath.Join(root, "home")
	for _, dir := range []string{
		filepath.Join(root, "tmp"), home, filepath.Join(home, ".pub-cache"),
		filepath.Join(home, "Library"), filepath.Join(home, "Library", "Caches"), filepath.Join(home, "Library", "Keychains"),
		filepath.Join(home, "Library", "Developer"), filepath.Join(home, "Library", "Developer", "Xcode"),
		filepath.Join(home, "Library", "Developer", "Xcode", "DerivedData"), filepath.Join(scope, "swift-packages"),
	} {
		if err := job.ownedDirectory(dir); err != nil {
			return "", err
		}
	}
	for _, link := range []struct{ cache, dest string }{
		{"pub-hosted", filepath.Join(home, ".pub-cache", "hosted")},
		{"pub-hosted-hashes", filepath.Join(home, ".pub-cache", "hosted-hashes")},
		{"pub-git", filepath.Join(home, ".pub-cache", "git")},
		{"swift-cache", filepath.Join(home, "Library", "Caches", "org.swift.swiftpm")},
	} {
		source := filepath.Join(scope, link.cache)
		if err := job.ownedDirectory(source); err != nil {
			return "", err
		}
		if err := os.Symlink(source, link.dest); err != nil {
			return "", err
		}
	}
	return root, nil
}

func (job nativeJob) ownedDirectory(path string) error {
	if err := os.Mkdir(path, 0700); err == nil {
		return os.Chown(path, int(job.Account.UID), int(job.Account.GID))
	} else if !errors.Is(err, fs.ErrExist) {
		return err
	}
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Uid != job.Account.UID || stat.Mode&0077 != 0 {
		return errors.New("native cache directory is not private to its CI account")
	}
	return nil
}

func (job nativeJob) copyTool(ctx context.Context, source, target string) error {
	if err := os.Mkdir(target, 0700); err != nil {
		return err
	}
	if runtime.GOOS != "darwin" || exec.CommandContext(ctx, "/bin/cp", "-cR", source+"/.", target).Run() != nil {
		if err := exec.CommandContext(ctx, "/bin/cp", "-R", source+"/.", target).Run(); err != nil {
			return fmt.Errorf("copy native tool template %s: %w", filepath.Base(source), err)
		}
	}
	if err := os.Chmod(target, 0700); err != nil {
		return err
	}
	return filepath.WalkDir(target, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return os.Lchown(path, int(job.Account.UID), int(job.Account.GID))
	})
}

func (n *nativeEngine) cacheSize(ctx context.Context, key string) (uint64, error) {
	if !cacheName.MatchString(key) {
		return 0, errors.New("invalid native cache scope")
	}
	root := filepath.Join(n.work, "caches", key)
	var total uint64
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if path == root && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() {
			total += uint64(info.Size())
		}
		return err
	})
	return total, err
}

func (n *nativeEngine) evictCache(_ context.Context, key string) error {
	if !cacheName.MatchString(key) {
		return errors.New("invalid native cache scope")
	}
	return removeChild(filepath.Join(n.work, "caches"), key)
}

func macAvailableRAM(raw string, pageSize uint64) uint64 {
	var pages uint64
	for _, line := range strings.Split(raw, "\n") {
		name, value, _ := strings.Cut(line, ":")
		switch name {
		case "Pages free", "Pages inactive", "Pages speculative":
			count, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(value), "."), 10, 64)
			pages += count
		}
	}
	return pages * pageSize
}
