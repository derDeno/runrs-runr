package scheduler

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/derDeno/runrs-runr/internal/host"
)

type Profile struct {
	Parallel     int    `json:"parallel"`
	CPUs         int    `json:"cpus"`
	MemoryBytes  uint64 `json:"memory_bytes"`
	MinFreeBytes uint64 `json:"min_free_bytes"`
}

type Config struct {
	Installations    []int64                   `json:"installations"`
	Hosts            map[string][]string       `json:"hosts"`
	Profiles         map[string]Profile        `json:"profiles"`
	IdleTimeout      string                    `json:"idle_timeout"`
	ParallelPerHost  int                       `json:"parallel_per_host"`
	HostSlots        map[string]int            `json:"host_slots,omitempty"`
	ProfileSlots     map[string]map[string]int `json:"profile_slots,omitempty"`
	MacInstallations map[string][]int64        `json:"-"`
	VMOnly           bool                      `json:"-"`
	idle             time.Duration
}

// RunnerSlots respects the agent's current capacity while a configuration
// change is waiting to be applied on the host. Older agents report zero.
func (c Config) RunnerSlots(name string, reported int) int {
	return min(cmp.Or(c.HostSlots[name], c.ParallelPerHost), max(1, reported))
}

func (c Config) RunnerProfileSlots(name, profile string, res host.Resources) int {
	reported := max(1, res.ProfileSlots[profile])
	return min(c.RunnerSlots(name, res.Parallel), reported, cmp.Or(c.ProfileSlots[name][profile], reported))
}

var identifier = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

func Load(path string) (Config, error) {
	var config Config
	file, err := os.Open(path)
	if err != nil {
		return config, err
	}
	defer file.Close()
	d := json.NewDecoder(file)
	d.DisallowUnknownFields()
	if err := d.Decode(&config); err != nil {
		return config, err
	}
	err = config.validate()
	return config, err
}

func (c *Config) validate() error {
	if len(c.Installations) == 0 || (len(c.Hosts) == 0 && !c.VMOnly) || len(c.Profiles) == 0 {
		return errors.New("pilot needs installations, hosts, and profiles")
	}
	if c.ParallelPerHost == 0 {
		c.ParallelPerHost = 1
	}
	if c.ParallelPerHost < 1 || c.ParallelPerHost > host.MaxRunnerSlots {
		return fmt.Errorf("parallel_per_host must be between 1 and %d", host.MaxRunnerSlots)
	}
	for name, slots := range c.HostSlots {
		if len(c.Hosts[name]) == 0 || slots < 1 || slots > host.MaxRunnerSlots {
			return fmt.Errorf("invalid slot limit for host %q", name)
		}
	}
	for name, profiles := range c.ProfileSlots {
		for profile, slots := range profiles {
			if !slices.Contains(c.Hosts[name], profile) || slots < 1 || slots > host.MaxRunnerSlots {
				return fmt.Errorf("invalid profile limit for %q on host %q", profile, name)
			}
		}
	}
	seen := map[int64]bool{}
	for _, id := range c.Installations {
		if id <= 0 || seen[id] {
			return errors.New("invalid or duplicate pilot installation")
		}
		seen[id] = true
	}
	c.idle = 2 * time.Minute
	if c.IdleTimeout != "" {
		var err error
		c.idle, err = time.ParseDuration(c.IdleTimeout)
		if err != nil || c.idle < time.Second {
			return errors.New("idle_timeout must be a duration of at least one second")
		}
	}
	for name, budget := range c.Profiles {
		if !identifier.MatchString(name) || budget.Parallel < 1 || budget.CPUs < 1 || budget.MemoryBytes == 0 || budget.MinFreeBytes == 0 {
			return fmt.Errorf("invalid scheduling budget for profile %q", name)
		}
	}
	for name, profiles := range c.Hosts {
		if !identifier.MatchString(name) || len(profiles) == 0 {
			return fmt.Errorf("invalid pilot host %q", name)
		}
		for _, profile := range profiles {
			if _, ok := c.Profiles[profile]; !ok {
				return fmt.Errorf("host %q uses unknown profile %q", name, profile)
			}
		}
	}
	return nil
}

func (c Config) ProfileNames() []string {
	names := make([]string, 0, len(c.Profiles))
	for name := range c.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
