package host

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

type docker struct{ socket, host, data, gcImage string }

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
		ID     string
		Name   string
		Config struct{ Labels map[string]string }
		State  struct {
			Status   string
			ExitCode int
		}
	}
	if err := json.Unmarshal(data, &result); err != nil || len(result) != 1 {
		return container{}, errors.New("unexpected Docker inspection response")
	}
	item := result[0]
	if item.Name != "/"+name || item.Config.Labels["io.runner-runner.host"] != d.host ||
		item.Config.Labels["io.runner-runner.assignment"] != id || item.ID != idText {
		return container{}, errors.New("Docker container identity does not match the assignment")
	}
	return container{ID: item.ID, State: item.State.Status, ExitCode: item.State.ExitCode,
		ProfileHash: item.Config.Labels["io.runner-runner.profile"]}, nil
}

func (d docker) Create(ctx context.Context, id string, profile Profile) (container, error) {
	args := []string{"container", "create", "--pull", "never", "--interactive", "--init",
		"--log-driver", "none", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--name", d.name(id)}
	if profile.CacheKind == "general" {
		args = append(args, "--platform", nativeLinuxPlatform)
	}
	args = append(args, d.labels(id, profile)...)
	if profile.CacheKind != "" {
		managed, err := d.prepareSandbox(ctx, id, profile)
		if err != nil {
			return container{}, err
		}
		args = append(args, managed...)
	}
	args = append(args, resourceArgs(profile.CPUs*1000-profile.DockerMilliCPU, profile.MemoryBytes-profile.DockerRAM)...)
	err := d.command(ctx, append(args, "--", profile.Image)...).Run()
	if err != nil {
		return container{}, errors.New("Docker refused to create the runner")
	}
	return d.Inspect(ctx, id)
}

func (d docker) labels(id string, profile Profile) []string {
	return []string{"--label", "io.runner-runner.host=" + d.host, "--label", "io.runner-runner.assignment=" + id,
		"--label", "io.runner-runner.profile=" + profileHash(profile)}
}

func resourceArgs(milliCPU int, ram uint64) []string {
	return []string{"--cpus", fmt.Sprintf("%d.%03d", milliCPU/1000, milliCPU%1000), "--memory", strconv.FormatUint(ram, 10)}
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
