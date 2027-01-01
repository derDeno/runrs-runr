package examples

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

func readExample(t *testing.T, path string, dest any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, dest); err != nil {
		t.Fatal(err)
	}
}

func TestLinuxPilots(t *testing.T) {
	var github struct{ Profiles map[string]string }
	readExample(t, "github.json", &github)
	workflow, err := os.ReadFile("pilot-workflow.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(workflow), "labels: "+github.Profiles["linux"]+"\n") {
		t.Fatal("the starter workflow must target the single Linux slot")
	}
	for _, pair := range []struct {
		agent, pilot string
		profiles     []string
	}{
		{"host-agent.json", "pilot.json", []string{"linux"}},
		{"linux-profiles-agent.json", "linux-profiles-pilot.json", []string{"linux", "linux-setup", "linux-docker", "general", "android"}},
	} {
		t.Run(pair.pilot, func(t *testing.T) {
			cfg, err := scheduler.Load(pair.pilot)
			if err != nil {
				t.Fatal(err)
			}
			var agent struct {
				Parallel int
				Profiles map[string]host.Profile
			}
			readExample(t, pair.agent, &agent)
			if len(agent.Profiles) != len(pair.profiles) || max(1, agent.Parallel) != cfg.ParallelPerHost {
				t.Fatal("agent capacity differs from pilot")
			}
			for _, name := range pair.profiles {
				p, ok := agent.Profiles[name]
				budget := cfg.Profiles[name]
				if !ok || !slices.Contains(cfg.Hosts["linux-01"], name) || github.Profiles[name] != "rr-"+name {
					t.Fatalf("missing route for %s", name)
				}
				if p.CPUs != budget.CPUs || p.MemoryBytes != budget.MemoryBytes || p.MinFreeBytes != budget.MinFreeBytes {
					t.Errorf("resource mismatch for %s", name)
				}
				if strings.HasPrefix(name, "linux") {
					if !strings.HasPrefix(p.Image, "ghcr.io/derdeno/runrs-runr-linux:") || p.Image != agent.Profiles["linux"].Image ||
						p.Linux().Sudo != (name != "linux") ||
						p.Linux().Docker != (name == "linux-docker") || p.RequireUniversal != (name != "linux") {
						t.Errorf("unexpected image or capabilities for %s", name)
					}
				}
			}
		})
	}
}
