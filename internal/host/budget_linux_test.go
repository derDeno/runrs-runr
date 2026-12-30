package host

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneralAgentDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-agent.json")
	for _, tc := range []struct {
		config, image string
	}{
		{`"profiles":{"general":{%s}}`, DefaultDockerImage},
		{`"trusted_docker":false,"profiles":{"general":{%s}}`, DefaultDockerImage},
		{`"trusted_docker":true,"profiles":{"general":{%s,"docker_image":"custom:dind","docker_memory_bytes":536870912,"docker_millicpus":500}}`, "custom:dind"},
	} {
		raw := `{"controller":"https://controller.test","ca_file":"ca.crt","docker_socket":"/var/run/docker.sock",` +
			fmt.Sprintf(tc.config, `"image":"runner","cpus":1,"memory_bytes":1073741824,"min_free_bytes":1,"cache_kind":"general","cache_version":"v1"`) + "}"
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := loadAgent(path)
		if err != nil {
			t.Fatal(err)
		}
		p := cfg.Profiles["general"]
		if p.DockerImage != tc.image || p.DockerRAM != 0 || p.DockerMilliCPU != 0 || p.CPUs != 1 || p.MemoryBytes != 1<<30 {
			t.Fatalf("unexpected General limits: %+v", p)
		}
	}
}

func TestJobBudgetSlots(t *testing.T) {
	p := Profile{CPUs: 2, MemoryBytes: 3 << 30}
	for _, driver := range []string{"systemd", "cgroupfs"} {
		for _, version := range []string{"1", "2"} {
			selectSlot := func(id, used string) jobBudget {
				t.Helper()
				b, err := selectBudget(driver+" "+version, "host", id, p, used)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			first := selectSlot("a", "")
			second := selectSlot("b", first.parent+" a\n")
			if first == second || selectSlot("b", second.parent+" b\n") != second || selectSlot("c", "") != first {
				t.Fatal("concurrent jobs, retries and reuse did not preserve slot ownership")
			}
			if driver == "systemd" {
				if !strings.HasSuffix(first.parent, ".slice") || strings.ContainsAny(first.parent, "/-") {
					t.Fatalf("invalid top-level slice: %s", first.parent)
				}
			} else if !strings.HasPrefix(first.parent, "/runrs-runr/") {
				t.Fatalf("invalid cgroupfs parent: %s", first.parent)
			}
			base := "/" + strings.TrimPrefix(first.parent, "/")
			if version == "1" {
				if first.cpuFile != "/sys/fs/cgroup/cpu"+base+"/cpu.cfs_quota_us" || first.memoryFile != "/sys/fs/cgroup/memory"+base+"/memory.limit_in_bytes" {
					t.Fatalf("unexpected v1 files: %+v", first)
				}
			} else if first.cpuFile != "/sys/fs/cgroup"+base+"/cpu.max" || first.memoryFile != "/sys/fs/cgroup"+base+"/memory.max" {
				t.Fatalf("unexpected v2 files: %+v", first)
			}
		}
	}
	if _, err := selectBudget("none 2", "host", "id", p, ""); err == nil {
		t.Fatal("accepted a Docker daemon without cgroups")
	}
}

func TestManagedGeneralSharedBudget(t *testing.T) {
	ctx, d, p := generalFixture(t)
	a, _ := startGeneralRunner(t, ctx, d, p, "budget-a", 1)
	b, _ := startGeneralRunner(t, ctx, d, p, "budget-b", 2)
	if a.cgroupParent == "" || a.cgroupParent == b.cgroupParent {
		t.Fatal("simultaneous jobs need independent budgets")
	}
	group, err := d.jobBudget(ctx, "budget-a", p)
	if err != nil || group.parent != a.cgroupParent {
		t.Fatalf("recovered a different parent: %+v %v", group, err)
	}
	args := []string{"run", "--rm", "--pull", "never", "--network", "none", "--cap-drop", "ALL", "--entrypoint", "cat"}
	args = appendMount(args, group.cpuFile, "/cpu,readonly")
	args = appendMount(args, group.memoryFile, "/ram,readonly")
	out, err := d.command(ctx, append(args, "--", p.DockerImage, "/cpu", "/ram")...).CombinedOutput()
	limits := strings.TrimSpace(string(out))
	if err != nil || (limits != "100000\n1073741824" && limits != "100000 100000\n1073741824") {
		t.Fatalf("incorrect aggregate CPU or memory limit: %s %v", out, err)
	}
	// With the former fixed split, this single step exceeded its 512 MiB cap.
	if out, err := d.command(ctx, "container", "exec", a.ID, "python3", "-c",
		"data = bytearray(600 * 1024 * 1024)").CombinedOutput(); err != nil {
		t.Fatalf("runner could not use idle daemon capacity: %v: %s", err, out)
	}
	engine, err := d.inspect(ctx, "budget-a", d.name("budget-a")+"-engine")
	if err != nil || engine.cgroupParent != group.parent {
		t.Fatalf("unexpected daemon budget: %+v %v", engine, err)
	}
	if out, err := d.command(ctx, "container", "exec", engine.ID, "dd", "if=/dev/zero", "of=/dev/null",
		"bs=600M", "count=1").CombinedOutput(); err != nil {
		t.Fatalf("daemon could not use idle runner capacity: %v: %s", err, out)
	}
}
