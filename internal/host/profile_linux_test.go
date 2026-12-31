package host

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func readFixtureProfile(t *testing.T, fields string) (Profile, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "host-agent.json")
	raw := `{"controller":"https://controller.test","ca_file":"ca.crt","docker_socket":"/var/run/docker.sock",
		"profiles":{"example":{"image":"fixture:1","cpus":1,"memory_bytes":1073741824,"min_free_bytes":1` + fields + `}}}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadAgent(path)
	return cfg.Profiles["example"], err
}

func TestExplicitLinuxExecution(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		want         LinuxExecution
		storage      bool
	}{
		{"plain", `"execution":{}`, LinuxExecution{}, false},
		{"sudo only", `"execution":{"sudo":true}`, LinuxExecution{Sudo: true}, false},
		{"docker only", `"execution":{"docker":true},"cache_version":"v1"`, LinuxExecution{Docker: true}, true},
		{"packages only", `"execution":{"caches":{"npm":true,"pip":true}},"cache_version":"v1"`,
			LinuxExecution{Caches: PackageCaches{NPM: true, Pip: true}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := readFixtureProfile(t, ","+tc.fields)
			if err != nil {
				t.Fatal(err)
			}
			if p.Linux() != tc.want || p.NeedsStorage() != tc.storage || (p.DockerImage == DefaultDockerImage) != tc.want.Docker {
				t.Fatalf("unexpected execution policy: %+v, %+v", p, p.Linux())
			}
			for _, supported := range []bool{false, true} {
				args := runnerSecurityArgs(p, RunnerBuild{sudo: supported})
				if slices.Contains(args, "SETUID") != (tc.want.Sudo && supported) ||
					slices.Contains(args, "no-new-privileges") == (tc.want.Sudo && supported) {
					t.Fatalf("unexpected runner privileges: %v", args)
				}
			}
		})
	}
}

func TestUniversalProfileAvailability(t *testing.T) {
	profiles := map[string]Profile{
		"linux":       {},
		"linux-setup": {RunnerContract: RunnerContract, RequireUniversal: true, Execution: &LinuxExecution{Sudo: true}},
	}
	for _, build := range []RunnerBuild{
		{}, {contract: RunnerContract, sudo: true}, {contract: "incompatible", universal: true},
		{contract: RunnerContract, sudo: true, universal: true},
	} {
		res := Resources{Profiles: []string{"linux", "linux-setup"}, ProfileSlots: map[string]int{"linux-setup": 2},
			runnerBuilds: map[string]RunnerBuild{"linux-setup": build}}
		res.filterLinuxProfiles(profiles)
		ready := build.universal && build.contract == RunnerContract
		if !slices.Contains(res.Profiles, "linux") || slices.Contains(res.Profiles, "linux-setup") != ready ||
			(res.ProfileSlots["linux-setup"] == 2) != ready || (res.ToolchainError == "") != ready {
			t.Fatalf("unexpected availability for %+v: %+v", build, res)
		}
	}
	build := RunnerBuild{universal: true, sudo: true}
	if slices.Contains(runnerSecurityArgs(profiles["linux"], build), "rr-sudo") ||
		!slices.Contains(runnerSecurityArgs(profiles["linux-setup"], build), "rr-sudo") {
		t.Fatal("only Setup should receive the sudo group")
	}
}

func TestRejectInvalidExecution(t *testing.T) {
	for _, fields := range []string{
		`"execution":{},"cache_kind":"general","cache_version":"v1"`,
		`"cache_kind":"unknown","cache_version":"v1"`,
		`"execution":{"caches":{"npm":true}}`,
		`"execution":{"docker":true}`,
		`"execution":{"caches":{"unknown":true}},"cache_version":"v1"`,
		`"execution":{"sudo":true},"docker_image":"custom:dind"`,
		`"execution":{},"docker_memory_bytes":1`,
	} {
		if _, err := readFixtureProfile(t, ","+fields); err == nil {
			t.Errorf("accepted conflicting or incomplete settings: %s", fields)
		}
	}
}

func TestIndependentPackageCaches(t *testing.T) {
	for _, name := range []string{"npm", "pip", "pub", "gradle"} {
		t.Run(name, func(t *testing.T) {
			p, err := readFixtureProfile(t, `,"execution":{"caches":{"`+name+`":true}},"cache_version":"v1"`)
			if err != nil {
				t.Fatal(err)
			}
			cmd := Assignment{InstallationID: 10, Profile: "example"}
			p.sandbox = cacheKey(cmd, p)
			d := docker{data: t.TempDir()}
			args, err := d.prepareSandbox(t.Context(), "job", p)
			if err != nil {
				t.Fatal(err)
			}
			for tool, env := range map[string]string{
				"npm": "npm_config_cache=/rr-cache/npm", "pip": "PIP_CACHE_DIR=/rr-cache/pip",
				"pub": "PUB_CACHE=/rr-cache/job-homes/job/pub", "gradle": "GRADLE_USER_HOME=/rr-cache/job-homes/job/gradle",
			} {
				if slices.Contains(args, env) != (tool == name) {
					t.Fatalf("unexpected configuration for %s: %v", tool, args)
				}
			}
			if strings.Contains(strings.Join(args, " "), "DOCKER_HOST=") {
				t.Fatal("package caching exposed a Docker socket")
			}
			if err := d.cleanToolHome(t.Context(), "job"); err != nil {
				t.Fatal(err)
			}
			p.Execution.Sudo = true
			if cacheKey(cmd, p) == p.sandbox {
				t.Fatal("permission change reused writable storage")
			}
		})
	}
}

func TestLegacyProfileIdentity(t *testing.T) {
	// Prepared containers carry these hashes and tasks.db holds the slot keys.
	for _, tc := range []struct {
		name, fields, hash string
		keys               []string
	}{
		{"linux", "", "cf3ad75ac8d221dee348c78cd1864f4b19de49125df7bd5935f8f80fffc448d5", nil},
		{"android", `,"cache_kind":"android","cache_version":"v1"`,
			"bd8fe45974734214ac977ceca86b9170b44cd195d3a8168166e3fd1f0fed45dd", []string{"af28d16dc54b9616", "adc9de86a0c32639"}},
		{"general", `,"cache_kind":"general","cache_version":"v1","docker_image":"custom:dind"`,
			"96d3cc7043806ed7a8d82f65be3f8a5d1cfe21f2683c1134d3585469c148b3c6", []string{"0b68dc758dacea1e", "24799b12f53f73d4"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := readFixtureProfile(t, tc.fields)
			if err != nil {
				t.Fatal(err)
			}
			for slot, suffix := range tc.keys {
				cmd := Assignment{InstallationID: 10, Profile: "example"}
				if got := slotCacheKey(cmd, p, slot); got != "i10-example-"+runtime.GOARCH+"-"+suffix {
					t.Fatalf("slot %d changed cache key to %s", slot, got)
				}
				p.sandbox = "held"
			}
			if got := profileHash(p); got != tc.hash {
				t.Fatalf("profile hash changed to %s", got)
			}
		})
	}
}

func TestPreparedCacheAfterRestart(t *testing.T) {
	ctx := t.Context()
	p, err := readFixtureProfile(t, `,"cache_kind":"general","cache_version":"v1"`)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"unchanged", "permissions", "disabled"} {
		t.Run(change, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tasks.db")
			engine := &memoryEngine{}
			profiles := map[string]Profile{"example": p}
			e, err := openExecutor(ctx, path, engine, profiles)
			if err != nil {
				t.Fatal(err)
			}
			cmd := Assignment{ID: "job", InstallationID: 10, Profile: "example", Action: Prepare}
			res := Resources{CPUs: 1, FreeRAM: 2 << 30, Disks: []Disk{{Path: "/docker", FreeBytes: 100}}}
			if err := e.accept(ctx, cmd, res, "/docker"); err != nil {
				t.Fatal(err)
			}
			assertPhase(t, e, cmd.ID, Prepared)
			if err := e.db.Close(); err != nil {
				t.Fatal(err)
			}
			reloaded := p
			switch change {
			case "permissions":
				policy := p.Linux()
				policy.Sudo = false
				reloaded.CacheKind, reloaded.Execution = "", &policy
			case "disabled":
				reloaded.CacheKind, reloaded.DockerImage = "", ""
			}
			profiles["example"] = reloaded
			e, err = openExecutor(ctx, path, engine, profiles)
			if err != nil {
				t.Fatal(err)
			}
			defer e.db.Close()
			cmd.Action, cmd.JIT = Start, "dGVzdA=="
			if err := e.accept(ctx, cmd, res, "/docker"); err != nil {
				t.Fatal(err)
			}
			if change == "unchanged" {
				assertPhase(t, e, cmd.ID, Starting)
			} else {
				assertPhase(t, e, cmd.ID, Blocked)
				if engine.creates != 0 {
					t.Fatal("created a runner after the prepared namespace changed")
				}
			}
		})
	}
}
