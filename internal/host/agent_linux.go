package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type agentConfig struct {
	agentConnection
	DockerSocket        string             `json:"docker_socket"`
	Profiles            map[string]Profile `json:"profiles"`
	Parallel            int                `json:"parallel"`
	LegacyTrustedDocker bool               `json:"trusted_docker,omitempty"`
	CacheHelperImage    string             `json:"cache_helper_image"`
}

var imageName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/@-]{0,255}$`)

var pinnedRunnerImage = regexp.MustCompile(`@sha256:[a-f0-9]{64}$`)

func RunAgent(ctx context.Context, configPath, data string, selfUpdate bool) error {
	if selfUpdate && os.Geteuid() == 0 {
		return errors.New("Linux agent self-updates require an unprivileged service account")
	}
	updater, err := openUpdater(data, selfUpdate)
	if err != nil {
		return err
	}
	config, err := loadAgent(configPath)
	if err != nil {
		return err
	}
	for _, profile := range config.Profiles {
		if profile.NeedsStorage() && (os.Getuid() != 10001 || os.Getgid() != 10001) {
			return errors.New("managed profiles require agent UID and GID 10001")
		}
	}
	return runAgent(ctx, config.agentConnection, data, config.Profiles, config.Parallel, updater, func(host, data string) agentEngine {
		return &docker{socket: config.DockerSocket, host: host, data: data, gcImage: config.CacheHelperImage}
	})
}

func (d *docker) report(ctx context.Context, profiles map[string]Profile) (Resources, error) {
	disk, err := d.storage(ctx)
	if err != nil {
		return Resources{}, err
	}
	if !filepath.IsAbs(disk) {
		return Resources{}, errors.New("Docker requires an absolute local storage path")
	}
	snapshot, err := resources(profiles, disk, d.data)
	snapshot.DockerRoot, snapshot.WorkRoot = disk, d.data
	if err == nil && time.Since(d.lastInventory) >= inventoryInterval {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		d.runnerBuilds = make(map[string]RunnerBuild, len(profiles))
		images := make(map[string]RunnerBuild)
		for name, profile := range profiles {
			build, ok := images[profile.Image]
			if !ok {
				build = d.runnerBuild(probe, profile.Image)
				images[profile.Image] = build
			}
			d.runnerBuilds[name] = build
		}
		d.lastInventory = time.Now()
	}
	snapshot.cacheFallback = d.cacheFallback
	snapshot.runnerBuilds = d.runnerBuilds
	snapshot.filterLinuxProfiles(profiles)
	return snapshot, err
}

func (snapshot *Resources) filterLinuxProfiles(profiles map[string]Profile) {
	snapshot.Profiles = slices.DeleteFunc(snapshot.Profiles, func(name string) bool {
		p, build := profiles[name], snapshot.runnerBuilds[name]
		if p.RequireUniversal && (!build.universal || (p.RunnerContract != "" && build.contract != p.RunnerContract)) {
			delete(snapshot.ProfileSlots, name)
			snapshot.ToolchainError = "Universal Linux image missing or incompatible."
			return true
		}
		return false
	})
}

func loadAgent(path string) (agentConfig, error) {
	var config agentConfig
	file, err := os.Open(path)
	if err != nil {
		return config, err
	}
	defer file.Close()
	reader := json.NewDecoder(file)
	reader.DisallowUnknownFields()
	if err := reader.Decode(&config); err != nil {
		return config, err
	}
	if err := config.agentConnection.validate(path); err != nil {
		return config, err
	}
	if !filepath.IsAbs(config.DockerSocket) || len(config.Profiles) == 0 {
		return config, errors.New("absolute Docker socket path and local profiles are required")
	}
	if config.Parallel == 0 {
		config.Parallel = 1
	}
	if config.Parallel < 1 || config.Parallel > MaxRunnerSlots || (config.CacheHelperImage != "" && !imageName.MatchString(config.CacheHelperImage)) {
		return config, errors.New("invalid Linux parallel limit or cache helper image")
	}
	for name, profile := range config.Profiles {
		if profile.PlaywrightCache != "" && !ValidCacheOrigin(profile.PlaywrightCache) {
			return config, errors.New("invalid Playwright cache origin")
		}
		if !identifier.MatchString(name) || !imageName.MatchString(profile.Image) || profile.CPUs < 1 ||
			profile.MemoryBytes < 6<<20 || profile.MinFreeBytes == 0 || profile.Parallel < 0 || profile.Parallel > config.Parallel {
			return config, fmt.Errorf("invalid local profile %q", name)
		}
		if profile.RunnerContract != "" && (profile.RunnerContract != RunnerContract || !pinnedRunnerImage.MatchString(profile.Image)) {
			return config, fmt.Errorf("profile %q needs a digest-pinned image with runner contract %s", name, RunnerContract)
		}
		if profile.Execution != nil && profile.CacheKind != "" {
			return config, fmt.Errorf("profile %q cannot combine execution with legacy cache_kind", name)
		}
		if profile.CacheKind != "" && profile.CacheKind != "general" && profile.CacheKind != "android" {
			return config, fmt.Errorf("profile %q has an unknown local cache kind", name)
		}
		if profile.NeedsStorage() && !identifier.MatchString(profile.CacheVersion) {
			return config, fmt.Errorf("profile %q needs a cache version", name)
		}
		if profile.Linux().Docker {
			if profile.DockerImage == "" {
				profile.DockerImage = DefaultDockerImage
			}
			if !imageName.MatchString(profile.DockerImage) || profile.MemoryBytes < MinDockerMemory {
				return config, fmt.Errorf("profile %q requires a valid Docker image and at least 256 MiB of shared memory", name)
			}
			profile.DockerRAM, profile.DockerMilliCPU = 0, 0
			config.Profiles[name] = profile
		} else if profile.DockerImage != "" || profile.DockerRAM != 0 || profile.DockerMilliCPU != 0 {
			return config, fmt.Errorf("profile %q cannot run a private Docker daemon", name)
		}
	}
	return config, nil
}

func resources(profiles map[string]Profile, paths ...string) (Resources, error) {
	snapshot := Resources{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), ProfileSlots: make(map[string]int)}
	for name, profile := range profiles {
		snapshot.Profiles = append(snapshot.Profiles, name)
		if profile.Parallel > 1 {
			snapshot.ProfileSlots[name] = profile.Parallel
		}
	}
	sort.Strings(snapshot.Profiles)
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return snapshot, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && (fields[0] == "MemAvailable:" || fields[0] == "MemTotal:") && fields[2] == "kB" {
			kb, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				return snapshot, err
			}
			if fields[0] == "MemTotal:" {
				snapshot.TotalRAM = kb * 1024
			} else {
				snapshot.FreeRAM = kb * 1024
			}
		}
	}
	seen := map[string]bool{}
	for _, path := range paths {
		if seen[path] {
			continue
		}
		seen[path] = true
		free, err := freeAt(path)
		if err != nil {
			return snapshot, fmt.Errorf("measure free disk at %s: %w", path, err)
		}
		snapshot.Disks = append(snapshot.Disks, Disk{path, free})
	}
	return snapshot, nil
}
