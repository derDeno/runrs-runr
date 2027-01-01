package host

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type docker struct {
	cacheFallback               bool
	socket, host, data, gcImage string
	lastInventory               time.Time
	runnerBuilds                map[string]RunnerBuild
}

const nativeLinuxPlatform = "linux/" + runtime.GOARCH

func (d docker) command(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "docker", append([]string{"--host", "unix://" + d.socket}, args...)...)
}

func (d docker) name(id string) string {
	key := sha256.Sum256([]byte(d.host + "\x00" + id))
	return fmt.Sprintf("rr-%s-%x", d.host, key[:8])
}

func (d docker) storage(ctx context.Context) (string, error) {
	raw, err := d.command(ctx, "info", "--format", "{{.DockerRootDir}}").Output()
	if err != nil {
		return "", errors.New("cannot determine the local Docker data directory")
	}
	return strings.TrimSpace(string(raw)), nil
}

func (d docker) runnerBuild(ctx context.Context, image string) RunnerBuild {
	build := RunnerBuild{Image: image}
	data, err := d.command(ctx, "image", "inspect", "--", image).Output()
	if err != nil {
		return build
	}
	var result []struct {
		ID, OS, Architecture string
		Config               struct{ Labels map[string]string }
	}
	if json.Unmarshal(data, &result) != nil || len(result) != 1 ||
		result[0].OS != "linux" || result[0].Architecture != runtime.GOARCH {
		return build
	}
	item := result[0]
	build.ImageID = item.ID
	build.contract = item.Config.Labels[RunnerContractLabel]
	build.universal = item.Config.Labels["io.runrs-runr.runner.universal"] == "1"
	build.sudo = build.universal || item.Config.Labels["io.runrs-runr.runner.sudo"] == "true"
	build.ImageBuild.Revision = item.Config.Labels["org.opencontainers.image.revision"]
	build.GitHubRunner = item.Config.Labels["io.runrs-runr.github-runner.version"]
	if build.GitHubRunner != "" {
		build.ImageBuild.Version = item.Config.Labels["org.opencontainers.image.version"]
	}
	return build
}

func (d docker) Inspect(ctx context.Context, id string) (container, error) {
	return d.inspect(ctx, id, d.name(id))
}

func (d docker) inspect(ctx context.Context, id, name string) (container, error) {
	raw, err := d.command(ctx, "container", "ls", "--all", "--no-trunc", "--filter",
		"name=^/"+name+"$", "--format", "{{.ID}}").Output()
	if err != nil {
		return container{}, errors.New("cannot list Docker containers")
	}
	idText := strings.TrimSpace(string(raw))
	if idText == "" {
		return container{}, errMissing
	}
	data, err := d.command(ctx, "container", "inspect", idText).Output()
	if err != nil {
		return container{}, errors.New("cannot inspect runner container")
	}
	var result []struct {
		ID         string
		Name       string
		Config     struct{ Labels map[string]string }
		HostConfig struct{ CgroupParent string }
		State      struct {
			Status   string
			ExitCode int
		}
	}
	if err := json.Unmarshal(data, &result); err != nil || len(result) != 1 {
		return container{}, errors.New("unexpected Docker inspection response")
	}
	item := result[0]
	if item.Name != "/"+name || item.Config.Labels["io.runrs-runr.host"] != d.host ||
		item.Config.Labels["io.runrs-runr.assignment"] != id || item.ID != idText {
		return container{}, errors.New("Docker container identity does not match the assignment")
	}
	return container{ID: item.ID, State: item.State.Status, ExitCode: item.State.ExitCode,
		ProfileHash: item.Config.Labels["io.runrs-runr.profile"], cgroupParent: item.HostConfig.CgroupParent}, nil
}

func runnerSecurityArgs(profile Profile, build RunnerBuild) []string {
	args := []string{"--cap-drop", "ALL"}
	if !profile.Linux().Sudo || !build.sudo {
		return append(args, "--security-opt", "no-new-privileges")
	}
	if build.universal {
		args = append(args, "--group-add", "rr-sudo")
	}
	// sudo and APT switch users, and dpkg restores package file ownership and modes.
	for _, capability := range []string{"SETUID", "SETGID", "AUDIT_WRITE", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID"} {
		args = append(args, "--cap-add", capability)
	}
	return args
}

func cacheAvailable(ctx context.Context, origin string) bool {
	if !ValidCacheOrigin(origin) {
		return false
	}
	client := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, "GET", origin+"/healthz", nil)
	if err != nil {
		return false
	}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == 200
}

func (d *docker) Create(ctx context.Context, id string, profile Profile) (container, error) {
	execution := profile.Linux()
	var build RunnerBuild
	if profile.RunnerContract != "" || execution.Sudo || profile.RequireUniversal {
		build = d.runnerBuild(ctx, profile.Image)
	}
	if profile.RequireUniversal && !build.universal {
		return container{}, errors.New("profile requires a universal Linux image")
	}
	if profile.RunnerContract != "" && build.contract != profile.RunnerContract {
		return container{}, fmt.Errorf("local runner image is missing or does not implement runner contract %s", profile.RunnerContract)
	}
	if profile.Execution != nil && execution.Sudo && !build.sudo {
		return container{}, errors.New("local runner image does not advertise requested sudo support")
	}
	args := []string{"container", "create", "--pull", "never", "--interactive", "--init",
		"--log-driver", "none", "--name", d.name(id)}
	args = append(args, runnerSecurityArgs(profile, build)...)
	if profile.PlaywrightCache != "" {
		d.cacheFallback = !cacheAvailable(ctx, profile.PlaywrightCache)
		if !d.cacheFallback {
			args = append(args, "--env", "PLAYWRIGHT_DOWNLOAD_HOST="+profile.PlaywrightCache+"/playwright")
		}
	}
	image := profile.Image
	if execution.Docker || execution.Sudo {
		args = append(args, "--platform", nativeLinuxPlatform)
	}
	if profile.RequireUniversal || (execution.Sudo && build.sudo) {
		// A local tag can change between inspection and creation.
		image = build.ImageID
	}
	args = append(args, d.labels(id, profile)...)
	if profile.NeedsStorage() {
		managed, err := d.prepareSandbox(ctx, id, profile)
		if err != nil {
			return container{}, err
		}
		args = append(args, managed...)
	}
	args = append(args, resourceArgs(profile)...)
	err := d.command(ctx, append(args, "--", image)...).Run()
	if err != nil {
		return container{}, errors.New("Docker refused to create the runner")
	}
	return d.Inspect(ctx, id)
}

func (d docker) labels(id string, profile Profile) []string {
	return []string{"--label", "io.runrs-runr.host=" + d.host, "--label", "io.runrs-runr.assignment=" + id,
		"--label", "io.runrs-runr.profile=" + profileHash(profile)}
}

func resourceArgs(p Profile) []string {
	return []string{"--cpus", strconv.Itoa(p.CPUs), "--memory", strconv.FormatUint(p.MemoryBytes, 10)}
}
func (d docker) Start(item container, jit string) error {
	cmd := d.command(context.Background(), "container", "start", "--attach", "--interactive", item.ID)
	// Keep terminal signals addressed to the agent away from Docker's signal proxy.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdin = strings.NewReader(jit + "\n")
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		return errors.New("cannot start Docker client")
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func (d docker) Remove(ctx context.Context, item container) error {
	if err := d.command(ctx, "container", "rm", "-v", item.ID).Run(); err != nil {
		return errors.New("cannot remove runner container")
	}
	return nil
}

func (d docker) Stop(ctx context.Context, item container) error {
	if err := d.command(ctx, "container", "stop", "--timeout", "8", item.ID).Run(); err != nil {
		return errors.New("cannot stop runner container")
	}
	return nil
}
