// Package host implements the versioned controller-to-host protocol.
package host

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

const Version = 2
const MaxRunnerSlots = 64

//go:embed runner_contract
var runnerContractFile string

var RunnerContract = strings.TrimSpace(runnerContractFile)

const RunnerContractLabel = "io.runrs-runr.runner.contract"

var identifier = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

type Disk struct {
	Path      string `json:"path"`
	FreeBytes uint64 `json:"free_bytes"`
}

type Resources struct {
	OS             string            `json:"os"`
	Arch           string            `json:"arch"`
	CPUs           int               `json:"cpus"`
	FreeRAM        uint64            `json:"free_ram_bytes"`
	Disks          []Disk            `json:"disks"`
	Profiles       []string          `json:"profiles"`
	DockerRoot     string            `json:"docker_root,omitempty"`
	WorkRoot       string            `json:"work_root,omitempty"`
	TotalRAM       uint64            `json:"total_ram_bytes,omitempty"`
	Parallel       int               `json:"parallel,omitempty"`
	ProfileSlots   map[string]int    `json:"profile_slots,omitempty"`
	Installations  []int64           `json:"installations,omitempty"`
	Toolchains     map[string]string `json:"toolchains,omitempty"`
	ToolchainError string            `json:"toolchain_error,omitempty"`
	cacheFallback  bool
	runnerBuilds   map[string]RunnerBuild
}

type Assignment struct {
	ID             string `json:"id"`
	Profile        string `json:"profile"`
	JIT            string `json:"jit,omitempty"`
	Action         string `json:"action,omitempty"`
	PolicyRevision int64  `json:"-"`
	InstallationID int64  `json:"installation_id,omitempty"`
	CacheBytes     uint64 `json:"cache_bytes,omitempty"`
	CacheHours     int    `json:"cache_hours,omitempty"`
}

const (
	Prepare = "prepare"
	Start   = "start"
	Cancel  = "cancel"
	Stop    = "stop"
)

func (a Assignment) action() string {
	if a.Action == "" {
		return Start
	}
	return a.Action
}

type Status struct {
	ID       string `json:"id"`
	Profile  string `json:"profile"`
	Phase    string `json:"phase"`
	Reason   string `json:"reason,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
}

const (
	Prepared = "prepared"
	Starting = "starting"
	Running  = "running"
	Exited   = "exited"
	Cleaned  = "cleaned"
	Rejected = "rejected"
	Blocked  = "blocked"
)

type Poll struct {
	Version   int        `json:"version"`
	Resources Resources  `json:"resources"`
	Statuses  []Status   `json:"statuses"`
	Inventory *Inventory `json:"inventory,omitempty"`
}

type Reply struct {
	Version    int          `json:"version"`
	Assignment *Assignment  `json:"assignment,omitempty"`
	Update     *AgentUpdate `json:"update,omitempty"`
	Cache      *CacheRules  `json:"cache,omitempty"`
}

type AgentUpdate struct {
	ID     string `json:"id"`
	Tag    string `json:"tag"`
	Digest string `json:"digest"`
}

const nativeCleanupPending = "Native workspace cleanup not confirmed"

// A failed cleanup affects every slot until a subsequent report clears it.
// The v2 phase and reason also cover agents predating this controller.
func (s Status) cleanupBlocked() bool {
	return s.Phase == Blocked || s.Phase == Exited && s.Reason != ""
}

func (p Poll) CleanupBlocked() bool {
	return p.Resources.ToolchainError == nativeCleanupPending || slices.ContainsFunc(p.Statuses, Status.cleanupBlocked)
}

func (p Poll) permits(a Assignment) bool {
	if a.action() == Stop || a.action() == Cancel {
		return true
	}
	if p.CleanupBlocked() {
		return false
	}
	r := p.Resources
	if r.OS != "darwin" {
		return a.Profile != "macos"
	}
	if a.Profile != "macos" || r.Parallel != 1 || r.ToolchainError != "" || !slices.Contains(r.Profiles, "macos") || !slices.Contains(r.Installations, a.InstallationID) {
		return false
	}
	for _, s := range p.Statuses {
		if s.ID != a.ID && s.Phase != Cleaned && s.Phase != Rejected {
			return false
		}
	}
	return true
}

func (p Poll) Idle() bool {
	if p.CleanupBlocked() {
		return false
	}
	for _, status := range p.Statuses {
		if status.Phase != Cleaned && status.Phase != Rejected {
			return false
		}
	}
	return true
}

func (p Poll) UpdatePlatform() string {
	if p.Inventory == nil || p.Inventory.Update == nil {
		return ""
	}
	return p.AgentPlatform()
}

func (p Poll) AgentPlatform() string {
	switch platform := p.Resources.OS + "-" + p.Resources.Arch; platform {
	case "linux-amd64", "linux-arm64", "darwin-arm64":
		return platform
	}
	return ""
}

type CacheLimit struct {
	Bytes       uint64
	Hours       int
	DiskReserve uint64
}
type CacheRules struct {
	Host     CacheLimit
	Profiles map[string]CacheLimit
}

func (p Poll) valid() bool {
	r := p.Resources
	if p.Version != Version || r.CPUs <= 0 || r.Parallel < 0 || r.Parallel > MaxRunnerSlots || (r.OS != "linux" && r.OS != "darwin") {
		return false
	}
	for name, slots := range r.ProfileSlots {
		if r.OS != "linux" || !identifier.MatchString(name) || slots < 1 || slots > max(1, r.Parallel) {
			return false
		}
	}
	if r.OS == "darwin" {
		if (r.Arch != "amd64" && r.Arch != "arm64") || r.Parallel != 1 || r.WorkRoot == "" || r.DockerRoot != "" ||
			len(r.Installations) == 0 || len(r.ToolchainError) > 160 || len(r.Profiles) > 1 ||
			(len(r.Profiles) == 1 && (r.Profiles[0] != "macos" || r.ToolchainError != "" ||
				r.Toolchains["xcode"] == "" || r.Toolchains["swift"] == "" || r.Toolchains["flutter"] == "")) {
			return false
		}
		for _, id := range r.Installations {
			if id <= 0 {
				return false
			}
		}
		for tool, version := range r.Toolchains {
			if (tool != "xcode" && tool != "swift" && tool != "flutter") || len(version) > 160 {
				return false
			}
		}
	}
	seen := map[string]bool{}
	for _, status := range p.Statuses {
		if !identifier.MatchString(status.ID) || !identifier.MatchString(status.Profile) || seen[status.ID] || len(status.Reason) > 256 {
			return false
		}
		switch status.Phase {
		case Prepared, Starting, Running, Exited, Cleaned, Rejected, Blocked:
		default:
			return false
		}
		seen[status.ID] = true
	}
	return true
}

func decode(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	in := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	in.DisallowUnknownFields()
	if err := in.Decode(dst); err != nil {
		return err
	}
	if in.Decode(new(any)) != io.EOF {
		return errors.New("expected a single JSON value")
	}
	return nil
}

func send(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func validAssignment(a Assignment) bool { return a.Valid() }

func (a Assignment) Valid() bool {
	if !identifier.MatchString(a.ID) || !identifier.MatchString(a.Profile) {
		return false
	}
	switch a.action() {
	case Prepare, Cancel, Stop:
		return a.JIT == ""
	case Start:
	default:
		return false
	}
	if len(a.JIT) == 0 || len(a.JIT) > 64<<10 {
		return false
	}
	_, err := base64.StdEncoding.Strict().DecodeString(a.JIT)
	// DecodeString ignores ASCII line breaks. The Runner bootstrap is line based.
	return err == nil && !containsNewline(a.JIT)
}
