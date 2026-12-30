package host

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Each pair of containers gets a common parent. Reuse empty parents instead
// of leaving a new cgroup or systemd slice behind for every completed job.
type jobBudget struct {
	parent, cpuFile, memoryFile string
}

func (d docker) jobBudget(ctx context.Context, id string, p Profile) (jobBudget, error) {
	info, err := d.command(ctx, "info", "--format", "{{.CgroupDriver}} {{.CgroupVersion}}").Output()
	if err != nil {
		return jobBudget{}, errors.New("cannot determine Docker cgroup support")
	}
	// Starts are serialized by the host agent. Include stopped and prepared
	// containers so a retry uses the same slot until cleanup has completed.
	used, err := d.command(ctx, "container", "ls", "--all", "--filter", "label=io.runrs-runr.host="+d.host,
		"--filter", "label=io.runrs-runr.budget", "--format",
		`{{.Label "io.runrs-runr.budget"}} {{.Label "io.runrs-runr.assignment"}}`).Output()
	if err != nil {
		return jobBudget{}, errors.New("cannot list Docker job budgets")
	}
	return selectBudget(strings.TrimSpace(string(info)), d.host, id, p, string(used))
}

func selectBudget(info, host, id string, p Profile, used string) (jobBudget, error) {
	driver, version, _ := strings.Cut(info, " ")
	if (driver != "systemd" && driver != "cgroupfs") || (version != "1" && version != "2") {
		return jobBudget{}, errors.New("General requires Docker with cgroup CPU and memory controllers")
	}
	owners := make(map[string]string)
	for line := range strings.SplitSeq(used, "\n") {
		if parent, assignment, ok := strings.Cut(line, " "); ok {
			owners[parent] = assignment
		}
	}
	// Keep names free of dashes so a systemd parent is a top-level slice.
	// Derive all bind paths locally, never from container labels.
	key := sha256.Sum256(fmt.Appendf(nil, "%s:%d:%d", host, p.CPUs, p.MemoryBytes))
	var parent string
	for slot := range MaxRunnerSlots {
		name := fmt.Sprintf("rr%xslot%d", key[:8], slot)
		candidate := "/runrs-runr/" + name
		if driver == "systemd" {
			candidate = name + ".slice"
		}
		if owners[candidate] == id {
			parent = candidate
			break
		}
		if _, busy := owners[candidate]; !busy && parent == "" {
			parent = candidate
		}
	}
	if parent == "" {
		return jobBudget{}, errors.New("no free Docker job budget")
	}
	path := "/" + strings.TrimPrefix(parent, "/")
	if version == "1" {
		return jobBudget{parent, "/sys/fs/cgroup/cpu" + path + "/cpu.cfs_quota_us",
			"/sys/fs/cgroup/memory" + path + "/memory.limit_in_bytes"}, nil
	}
	return jobBudget{parent, "/sys/fs/cgroup" + path + "/cpu.max", "/sys/fs/cgroup" + path + "/memory.max"}, nil
}

func (b jobBudget) args() []string {
	return []string{"--cgroup-parent", b.parent, "--label", "io.runrs-runr.budget=" + b.parent}
}

// Docker creates the parent when the daemon starts. The unprivileged agent
// uses a short-lived helper with access only to the two limit files. Neither
// job container gets these mounts. Fail before starting the runner on error.
func (d docker) limitBudget(ctx context.Context, b jobBudget, p Profile) error {
	quota := strconv.FormatInt(int64(p.CPUs)*100000, 10)
	if strings.HasSuffix(b.cpuFile, "/cpu.max") {
		quota += " 100000"
	}
	args := []string{"run", "--rm", "--pull", "never", "--platform", nativeLinuxPlatform,
		"--network", "none", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--read-only", "--entrypoint", "sh"}
	args = appendMount(args, b.cpuFile, "/rr-cpu")
	args = appendMount(args, b.memoryFile, "/rr-memory")
	args = append(args, "--", p.DockerImage, "-ec", `echo "$1" > /rr-cpu && echo "$2" > /rr-memory`,
		"job-budget", quota, strconv.FormatUint(p.MemoryBytes, 10))
	if err := d.command(ctx, args...).Run(); err != nil {
		return errors.New("cannot enforce the shared General CPU and memory budget")
	}
	return nil
}
