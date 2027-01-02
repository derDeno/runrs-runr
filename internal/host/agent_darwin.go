package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type macConfig struct {
	agentConnection
	WorkRoot     string           `json:"work_root"`
	Runner       string           `json:"runner_template"`
	DeveloperDir string           `json:"developer_dir"`
	Flutter      string           `json:"flutter_template"`
	ExtraPath    []string         `json:"extra_path,omitempty"`
	Accounts     map[int64]string `json:"installations"`
	Profile      Profile          `json:"profile"`
}

func RunAgent(ctx context.Context, configPath, data string, selfUpdate bool) error {
	if os.Geteuid() != 0 {
		return errors.New("macOS agent needs root to start jobs as dedicated CI accounts")
	}
	configPath, err := trustedMacPath(configPath, false)
	if err != nil {
		return err
	}
	data, err = trustedMacPath(data, true)
	if err != nil {
		return err
	}
	state, err := os.Stat(data)
	if err != nil || data == "/" || state.Mode().Perm() != 0700 {
		return errors.New("macOS agent needs a root-owned state directory with mode 0700")
	}
	updater, err := openUpdater(data, selfUpdate)
	if err != nil {
		return err
	}
	config, accounts, err := loadMacConfig(configPath, data)
	if err != nil {
		return err
	}
	program, err := os.Executable()
	if err != nil {
		return err
	}
	program, err = trustedMacPath(program, false)
	if err != nil {
		return err
	}
	profiles := map[string]Profile{"macos": config.Profile}
	return runAgent(ctx, config.agentConnection, data, profiles, 1, updater, func(_ string, data string) agentEngine {
		return &nativeEngine{
			data: data, work: config.WorkRoot, program: []string{program}, accounts: accounts, lookup: macAccount,
			template: nativeJob{Runner: config.Runner, Flutter: config.Flutter, DeveloperDir: config.DeveloperDir, ExtraPath: config.ExtraPath},
		}
	})
}

func loadMacConfig(path, data string) (macConfig, map[int64]nativeAccount, error) {
	var config macConfig
	file, err := os.Open(path)
	if err != nil {
		return config, nil, err
	}
	defer file.Close()
	reader := json.NewDecoder(file)
	reader.DisallowUnknownFields()
	if err := reader.Decode(&config); err != nil {
		return config, nil, err
	}
	if err := config.agentConnection.validate(path); err != nil {
		return config, nil, err
	}
	config.CAFile, err = trustedMacPath(config.CAFile, false)
	if err != nil {
		return config, nil, err
	}
	for _, value := range []*string{&config.WorkRoot, &config.Runner, &config.Flutter} {
		root, err := trustedMacPath(*value, true)
		if err != nil {
			return config, nil, err
		}
		*value = root
	}
	config.DeveloperDir, err = checkMacPath(config.DeveloperDir, true, true)
	if err != nil {
		return config, nil, err
	}
	if config.WorkRoot == "/" || overlap(config.WorkRoot, data) || overlap(config.WorkRoot, config.Runner) ||
		overlap(config.WorkRoot, config.Flutter) || overlap(config.WorkRoot, config.DeveloperDir) {
		return config, nil, errors.New("macOS work, private state and tool directories must be separate")
	}
	work, err := os.Stat(config.WorkRoot)
	if err != nil || work.Mode().Perm()&0001 == 0 {
		return config, nil, errors.New("macOS work root must allow the dedicated CI accounts to traverse it")
	}
	for i, path := range config.ExtraPath {
		config.ExtraPath[i], err = trustedMacPath(path, true)
		if err != nil || strings.Contains(config.ExtraPath[i], ":") {
			return config, nil, errors.New("extra tool paths must be trusted absolute directories")
		}
	}
	p := &config.Profile
	if p.Parallel < 0 || p.Parallel > 1 || p.PlaywrightCache != "" || p.CPUs <= 0 || p.MemoryBytes == 0 || p.MinFreeBytes == 0 || !identifier.MatchString(p.CacheVersion) ||
		p.Image != "" || p.DockerImage != "" || p.DockerRAM != 0 || p.DockerMilliCPU != 0 || p.CacheKind != "" || p.Execution != nil || p.RequireUniversal {
		return config, nil, errors.New("macOS profile needs native resource limits and a cache version")
	}
	p.CacheKind = "macos"
	accounts := make(map[int64]nativeAccount, len(config.Accounts))
	ids := map[uint32]bool{}
	for id, name := range config.Accounts {
		account, err := macAccount(name)
		if id <= 0 || err != nil || ids[account.UID] {
			return config, nil, fmt.Errorf("installation %d needs its own dedicated standard CI account", id)
		}
		accounts[id], ids[account.UID] = account, true
	}
	if len(accounts) == 0 {
		return config, nil, errors.New("configure at least one GitHub installation account")
	}
	return config, accounts, nil
}

func macAccount(name string) (nativeAccount, error) {
	account, err := user.Lookup(name)
	if err != nil {
		return nativeAccount{}, err
	}
	uid, uidErr := strconv.ParseUint(account.Uid, 10, 32)
	gid, gidErr := strconv.ParseUint(account.Gid, 10, 32)
	groups, err := account.GroupIds()
	if uidErr != nil || gidErr != nil || err != nil || uid < 501 || gid == 0 || gid == 80 ||
		slices.Contains(groups, "0") || slices.Contains(groups, "80") {
		return nativeAccount{}, errors.New("expected a standard macOS user")
	}
	return nativeAccount{UID: uint32(uid), GID: uint32(gid), Name: account.Username}, nil
}

func trustedMacPath(path string, directory bool) (string, error) {
	return checkMacPath(path, directory, false)
}

func macAdmin(uid uint32) bool {
	account, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil {
		return false
	}
	groups, err := account.GroupIds()
	return err == nil && slices.Contains(groups, "80")
}

func checkMacPath(path string, directory, developer bool) (string, error) {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\r\n") {
		return "", errors.New("macOS paths must be absolute")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	for current := resolved; ; current = filepath.Dir(current) {
		info, err := os.Stat(current)
		if err != nil {
			return "", err
		}
		var stat unix.Stat_t
		if err := unix.Stat(current, &stat); err != nil {
			return "", err
		}
		wantDirectory := directory || current != resolved
		writable := info.Mode().Perm()&0002 != 0 || (info.Mode().Perm()&0020 != 0 && stat.Gid != 0 && stat.Gid != 80)
		adminAllowed := developer && macXcodeComponent(resolved, current)
		if (stat.Uid != 0 && !(adminAllowed && macAdmin(stat.Uid))) || writable || (wantDirectory && !info.IsDir()) ||
			(!wantDirectory && !info.Mode().IsRegular()) {
			owner := "root"
			if adminAllowed {
				owner = "root or a local administrator"
			}
			return "", fmt.Errorf("macOS path must be controlled by %s: %s (uid=%d gid=%d mode=%04o)", owner, current, stat.Uid, stat.Gid, info.Mode().Perm())
		}
		if filepath.Dir(current) == current {
			return resolved, nil
		}
	}
}

func overlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func (n *nativeEngine) report(ctx context.Context, _ map[string]Profile) (Resources, error) {
	snapshot := Resources{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), WorkRoot: n.work}
	for id := range n.accounts {
		snapshot.Installations = append(snapshot.Installations, id)
	}
	slices.Sort(snapshot.Installations)
	disk, err := freeAt(n.work)
	if err != nil {
		return snapshot, err
	}
	snapshot.Disks = []Disk{{Path: n.work, FreeBytes: disk}}
	snapshot.TotalRAM, err = unix.SysctlUint64("hw.memsize")
	if err != nil {
		return snapshot, err
	}
	raw, err := exec.CommandContext(ctx, "/usr/bin/vm_stat").Output()
	if err != nil {
		return snapshot, err
	}
	snapshot.FreeRAM = min(snapshot.TotalRAM, macAvailableRAM(string(raw), uint64(os.Getpagesize())))
	if time.Since(n.probed) >= inventoryInterval {
		// Avoid starting inventory commands in an account running a workflow.
		for _, saved := range n.accounts {
			current, err := macAccount(saved.Name)
			if err != nil || current != saved {
				snapshot.ToolchainError = "Native CI account changed"
				return snapshot, nil
			}
		}
		account := n.accounts[snapshot.Installations[0]]
		if busy, err := nativeAccountBusy(ctx, account); err == nil && !busy {
			n.toolchains, n.toolchainError = n.template.probe(ctx, n.work, account)
		} else if n.probed.IsZero() {
			n.toolchainError = "Xcode checks need an idle CI account"
		}
		n.runnerVersion = templateRunnerVersion(n.template.Runner)
		n.probed = time.Now()
	}
	snapshot.Toolchains, snapshot.ToolchainError = n.toolchains, n.toolchainError
	snapshot.runnerBuilds = map[string]RunnerBuild{"macos": {GitHubRunner: n.runnerVersion}}
	if n.toolchainError == "" {
		snapshot.Profiles = []string{"macos"}
	}
	return snapshot, nil
}

func templateRunnerVersion(template string) string {
	path, err := trustedMacPath(filepath.Join(template, "bin", "Runner.Listener.deps.json"), false)
	if err != nil {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	var metadata struct{ Libraries map[string]json.RawMessage }
	if json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&metadata) != nil {
		return ""
	}
	for library := range metadata.Libraries {
		if version, ok := strings.CutPrefix(library, "Runner.Listener/"); ok && len(version) <= 64 {
			return version
		}
	}
	return ""
}

func (job nativeJob) probe(ctx context.Context, work string, account nativeAccount) (map[string]string, string) {
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	versions := map[string]string{}
	for _, file := range []string{filepath.Join(job.Runner, "bin", "Runner.Listener"), filepath.Join(job.Flutter, "bin", "flutter")} {
		if stat, err := os.Stat(file); err != nil || stat.Mode().Perm()&0111 == 0 || !stat.Mode().IsRegular() {
			return versions, "Runner or Flutter template is unavailable"
		}
	}
	home, err := os.MkdirTemp(work, "probe-")
	if err != nil {
		return versions, "Cannot create a temporary home for Xcode checks"
	}
	defer os.RemoveAll(home)
	if err := os.Chown(home, int(account.UID), int(account.GID)); err != nil {
		return versions, "Cannot prepare the CI account for Xcode checks"
	}
	for _, tool := range []struct{ name, path, arg string }{
		{"xcode", "/usr/bin/xcodebuild", "-version"}, {"swift", "/usr/bin/swift", "--version"},
	} {
		command := account.toolCommand(probe, home, job.DeveloperDir, tool.path, tool.arg)
		out, err := command.Output()
		version := strings.Join(strings.Fields(string(out)), " ")
		if err != nil || version == "" {
			return versions, "Cannot read " + tool.name + " version. Check Xcode installation and initial setup."
		}
		versions[tool.name] = strings.ToValidUTF8(version[:min(len(version), 160)], "")
	}
	flutter, err := os.ReadFile(filepath.Join(job.Flutter, "bin", "cache", "flutter.version.json"))
	var version struct {
		FrameworkVersion string `json:"frameworkVersion"`
	}
	if err != nil || json.Unmarshal(flutter, &version) != nil || version.FrameworkVersion == "" || len(version.FrameworkVersion) > 160 {
		return versions, "Flutter template needs flutter --version --machine and flutter precache --ios"
	}
	versions["flutter"] = version.FrameworkVersion
	command := account.toolCommand(probe, home, job.DeveloperDir, "/usr/bin/xcrun", "--sdk", "iphoneos", "--show-sdk-version")
	if out, err := command.Output(); err != nil || strings.TrimSpace(string(out)) == "" {
		return versions, "iOS SDK is unavailable in the selected Xcode installation"
	}
	return versions, ""
}
