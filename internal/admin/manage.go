package admin

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/webui"
)

type connectionView struct {
	github.Connection
	State string
	Pilot bool
	Repos []repositoryView
}

type repositoryView struct {
	github.Repository
	Selected bool
}

type hostView struct {
	host.HostRecord
	Fresh, RunnerReportFresh, Draining, CleanupBlocked bool
	OfflineSince, RunnerOfflineSince                   string
	AgentUpdate                                        string `json:",omitempty"`
	CanUpgradeAgent                                    bool   `json:",omitempty"`
}

type limitView struct {
	Scope, Name, Profile string
	Limits               control.Limits
}

var adminPages = map[string]string{
	"/admin": "Settings", "/admin/hosts": "Hosts", "/admin/audit": "Audit log",
	"/admin/appearance": "Appearance", "/admin/github": "GitHub access",
	"/admin/limits": "Resource limits",
}

type managementPage struct {
	webui.Page
	webui.Scheduling
	ControllerBuild      buildinfo.Info
	HostTimeoutSeconds   int
	RunnerTimeoutSeconds int
	HasHosts             bool
	Connections          []connectionView
	Hosts                []hostView
	Limits               []limitView
	History              []control.Audit
}

func (s *Server) management(r *http.Request, path string) (managementPage, error) {
	ctx := r.Context()
	state, err := s.Store.Read(ctx)
	if err != nil {
		return managementPage{}, errors.New("operator settings unavailable")
	}
	data := managementPage{
		ControllerBuild:      buildinfo.Current(),
		HostTimeoutSeconds:   int(state.HostTimeout() / time.Second),
		RunnerTimeoutSeconds: int(state.RunnerTimeout() / time.Second),
		Page:                 webui.New(r, adminPages[path], CSRF(r), s.Managed),
		Scheduling:           webui.Scheduling{Pilot: s.Scheduler != nil, Paused: state.StartsPaused},
		HasHosts:             s.Hosts != nil,
	}
	if path == "/admin" || path == "/admin/github" {
		for _, connection := range s.Observer.Connections() {
			entry := connectionView{Connection: connection, State: state.Installation(connection.ID),
				Pilot: s.pilotEnabled(state, connection.ID)}
			for _, repo := range connection.Repositories {
				entry.Repos = append(entry.Repos, repositoryView{Repository: repo, Selected: !state.ExcludedRepos[control.RepositoryKey(connection.ID, repo.ID)]})
			}
			data.Connections = append(data.Connections, entry)
		}
	}
	if s.Hosts != nil && (path == "/admin/hosts" || path == "/admin/limits") {
		hosts, err := s.Hosts.List(ctx)
		if err != nil {
			return managementPage{}, errors.New("host registry unavailable")
		}
		now := time.Now()
		for _, item := range hosts {
			if path != "/admin/limits" {
				var update string
				if s.Relay != nil {
					update = s.Relay.UpdateStatus(item)
				}
				data.Hosts = append(data.Hosts, hostView{
					HostRecord:         item,
					CleanupBlocked:     item.Poll != nil && item.Poll.CleanupBlocked(),
					AgentUpdate:        update,
					CanUpgradeAgent:    s.Managed && s.AgentUpgrade != nil && item.UpgradePlatform(now, state.HostTimeout()) != "",
					Fresh:              item.ReportFresh(now, state.HostTimeout()),
					RunnerReportFresh:  item.ReportFresh(now, state.EffectiveRunnerTimeout()),
					OfflineSince:       item.OfflineSince(now, state.HostTimeout()),
					RunnerOfflineSince: item.OfflineSince(now, state.EffectiveRunnerTimeout()),
					Draining:           state.DrainingHosts[item.Name],
				})
				continue
			}
			if data.Pilot && item.Enrollment == "enrolled" {
				data.Limits = append(data.Limits, limitView{Scope: "host", Name: item.Name, Limits: state.Hosts[item.Name]})
				if item.Poll != nil {
					for _, profile := range s.Pilot.ProfileNames() {
						if slices.Contains(item.Poll.Resources.Profiles, profile) {
							data.Limits = append(data.Limits, limitView{Scope: "host-profile", Name: item.Name, Profile: profile, Limits: state.HostProfiles[item.Name][profile]})
						}
					}
				}
			}
		}
	}
	if path == "/admin/limits" {
		for _, profile := range s.Pilot.ProfileNames() {
			data.Limits = append(data.Limits, limitView{Scope: "profile", Name: profile, Limits: state.Profiles[profile]})
		}
	}
	if path == "/admin/audit" {
		data.History, err = s.Store.History(ctx, 40)
		if err != nil {
			return managementPage{}, errors.New("audit log unavailable")
		}
	}
	return data, nil
}

func (s *Server) change(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	action := r.PostForm.Get("action")
	target := r.PostForm.Get("target")
	audit := control.Audit{Actor: "admin", Action: action, Target: target}
	path := "/admin"
	var invitation, command string
	var err error
	switch action {
	case "timeouts":
		hostSeconds, hostErr := strconv.Atoi(r.PostForm.Get("host_timeout_seconds"))
		runnerSeconds, runnerErr := strconv.Atoi(r.PostForm.Get("runner_timeout_seconds"))
		if hostErr != nil || runnerErr != nil ||
			hostSeconds < 5 || hostSeconds > 3600 || runnerSeconds < 5 || runnerSeconds > 3600 {
			err = errors.New("Enter whole seconds from 5 to 3600 for both timeouts.")
			break
		}
		audit.Target = "Controller"
		audit.Detail = fmt.Sprintf("Host %d s, Runner %d s", hostSeconds, runnerSeconds)
		err = s.Store.Change(ctx, audit, func(state *control.Settings) error {
			state.HostSeconds, state.RunnerSeconds = hostSeconds, runnerSeconds
			return nil
		})
	case "pause", "resume":
		s.hostChanges.Lock()
		defer s.hostChanges.Unlock()
		paused := action == "pause"
		err = s.Store.Change(ctx, audit, func(state *control.Settings) error {
			state.StartsPaused = paused
			return nil
		})
		if err == nil {
			webui.JSON(w, http.StatusOK, map[string]bool{"Paused": paused})
			return
		}
	case "connection", "repository", "pilot":
		path = "/admin/github"
		err = s.changeConnection(r, audit)
	case "test connection":
		path = "/admin/github"
		id, _, parseErr := s.connection(target)
		if parseErr != nil {
			err = parseErr
		} else {
			result := s.Observer.TestConnection(ctx, id)
			audit.Detail = "Access verified"
			if result != nil {
				audit.Detail = clip(result.Error())
			}
			if err = s.Store.Record(ctx, audit); err == nil {
				err = result
			}
		}
	case "upgrade agent":
		if !s.Managed || s.AgentUpgrade == nil {
			err = errors.New("agent upgrade commands require a managed controller")
		} else if err = s.AgentUpgrade(w, r); err == nil {
			return
		}
	case "invite", "approve", "revoke", "drain", "accept jobs", "update agent":
		path = "/admin/hosts"
		invitation, err = s.changeHost(r, audit)
		if invitation != "" {
			command = "runrs-runr-agent -host-config=/etc/runrs-runr/host-agent.json -data=/var/lib/runrs-runr"
		}
	case "limits":
		path = "/admin/limits"
		err = s.changeLimits(r, audit)
	default:
		err = errors.New("unknown administrator action")
	}
	if err != nil {
		webui.JSON(w, http.StatusBadRequest, map[string]string{"Notice": clip(err.Error())})
		return
	}
	if invitation != "" {
		webui.JSON(w, http.StatusOK, map[string]string{"Notice": "Enrollment code created", "Invitation": invitation, "Command": command})
		return
	}
	notice := "saved"
	if action == "test connection" {
		notice = "verified"
	}
	webui.Navigate(w, path+"?notice="+notice)
}

func (s *Server) pilotEnabled(policy control.Snapshot, id int64) bool {
	if override, ok := policy.PilotEnabled[id]; ok {
		return override
	}
	return slices.Contains(s.Pilot.Installations, id)
}

func (s *Server) connection(value string) (int64, github.Connection, error) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err == nil {
		for _, connection := range s.Observer.Connections() {
			if connection.ID == id {
				return id, connection, nil
			}
		}
	}
	return 0, github.Connection{}, errors.New("No GitHub App connection is configured for this organization.")
}

func (s *Server) changeConnection(r *http.Request, audit control.Audit) error {
	id, connection, err := s.connection(audit.Target)
	if err != nil {
		return err
	}
	ctx := r.Context()
	value := r.PostForm.Get("value")
	if audit.Action == "connection" && value == control.Disconnected && s.Scheduler != nil {
		active, err := s.Scheduler.Active(ctx, "", id)
		if err != nil {
			return err
		}
		if active {
			return errors.New("Pause GitHub access for this organization and wait for all reservations to clear before disconnecting.")
		}
	}
	audit.Detail = value
	if audit.Action == "repository" {
		audit.Detail = "repository " + clip(r.PostForm.Get("repo")) + " selected=" + value
	}
	return s.Store.Change(ctx, audit, func(current *control.Settings) error {
		switch audit.Action {
		case "connection":
			switch value {
			case control.Active, control.Paused, control.Disconnected:
			default:
				return errors.New("invalid connection state")
			}
			set(&current.Installations, id, value)
		case "repository":
			repo, err := strconv.ParseInt(r.PostForm.Get("repo"), 10, 64)
			if err != nil || !slices.ContainsFunc(connection.Repositories, func(item github.Repository) bool { return item.ID == repo }) {
				return errors.New("This repository is not configured for this GitHub App connection.")
			}
			selected, err := strconv.ParseBool(value)
			if err != nil {
				return err
			}
			set(&current.ExcludedRepos, control.RepositoryKey(id, repo), !selected)
		case "pilot":
			if s.Scheduler == nil {
				return errors.New("pilot configuration is required")
			}
			enabled, err := strconv.ParseBool(value)
			if err != nil {
				return err
			}
			if enabled {
				for _, other := range s.Observer.Connections() {
					if other.ID != id && strings.EqualFold(other.Organization, connection.Organization) &&
						s.pilotEnabled(control.Snapshot{Settings: *current}, other.ID) {
						return errors.New("Another GitHub App is already selected for this organization in the pilot.")
					}
				}
			}
			set(&current.PilotEnabled, id, enabled)
		}
		return nil
	})
}

func (s *Server) changeHost(r *http.Request, audit control.Audit) (string, error) {
	if s.Hosts == nil {
		return "", errors.New("host listener is disabled")
	}
	ctx := r.Context()
	name := audit.Target
	// Serialize resuming and queuing, without holding the lock during the
	// network request for release metadata.
	if audit.Action == "accept jobs" {
		s.hostChanges.Lock()
		defer s.hostChanges.Unlock()
	}
	var item host.HostRecord
	var err error
	if audit.Action != "invite" {
		item, err = s.findHost(ctx, name)
		if err != nil {
			return "", err
		}
	}
	if (audit.Action == "accept jobs" || audit.Action == "update agent") && s.Relay != nil && s.Relay.UpdateStatus(item) == host.UpdatePending {
		return "", errors.New("wait for the agent update to finish")
	}
	if audit.Action == "drain" || audit.Action == "accept jobs" {
		return "", s.Store.Change(ctx, audit, func(state *control.Settings) error {
			set(&state.DrainingHosts, name, audit.Action == "drain")
			return nil
		})
	}
	if audit.Action == "revoke" || audit.Action == "update agent" {
		state, err := s.Store.Read(ctx)
		if err != nil {
			return "", err
		}
		if audit.Action == "update agent" {
			if s.Relay == nil || s.AgentRelease == nil || !item.ReportFresh(time.Now(), state.HostTimeout()) ||
				item.Poll.UpdatePlatform() == "" {
				return "", errors.New("agent updates require an online host with self-updates enabled")
			}
			if !state.StartsPausedFor(name) {
				return "", errors.New("Pause Scheduling in the top bar or drain the host under Operations → Hosts.")
			}
		} else if item.Enrollment == "enrolled" && !state.DrainingHosts[name] {
			return "", errors.New("drain the host before revoking its access")
		}
		if s.Scheduler != nil {
			active, err := s.Scheduler.Active(ctx, name, 0)
			if err != nil {
				return "", err
			}
			if active {
				return "", errors.New("wait for the host's reservation to clear")
			}
		}
		if item.Poll != nil && !item.Poll.Idle() {
			return "", errors.New("host has an unfinished local assignment")
		}
		if audit.Action == "update agent" {
			release, err := s.AgentRelease(ctx, item.Poll.UpdatePlatform())
			if err != nil {
				return "", err
			}
			s.hostChanges.Lock()
			defer s.hostChanges.Unlock()
			current, err := s.Store.Read(ctx)
			if err != nil {
				return "", err
			}
			if current.Revision != state.Revision {
				return "", errors.New("host is not ready for an agent update")
			}
			audit.Detail = release.Tag
			if err := s.Store.Record(ctx, audit); err != nil {
				return "", err
			}
			return "", s.Relay.QueueUpdate(item, release)
		}
	}
	audit.Detail = "requested"
	if err := s.Store.Record(ctx, audit); err != nil {
		return "", err
	}
	var invite string
	switch audit.Action {
	case "invite":
		invite, err = s.Hosts.Invite(ctx, name)
	case "approve":
		err = s.Hosts.Approve(ctx, name, r.PostForm.Get("fingerprint"))
	case "revoke":
		err = s.Hosts.Revoke(ctx, name)
	}
	audit.Detail = "completed"
	if err != nil {
		audit.Detail = clip(err.Error())
	}
	auditErr := s.Store.Record(ctx, audit)
	return invite, errors.Join(err, auditErr)
}

func (s *Server) findHost(ctx context.Context, name string) (host.HostRecord, error) {
	if s.Hosts == nil {
		return host.HostRecord{}, errors.New("host listener is disabled")
	}
	items, err := s.Hosts.List(ctx)
	if err != nil {
		return host.HostRecord{}, err
	}
	for _, item := range items {
		if item.Name == name {
			return item, nil
		}
	}
	return host.HostRecord{}, errors.New("unknown host")
}

func (s *Server) changeLimits(r *http.Request, audit control.Audit) error {
	scope, profile := r.PostForm.Get("scope"), r.PostForm.Get("profile")
	ctx := r.Context()
	maximum := 1
	if scope == "profile" {
		budget, ok := s.Pilot.Profiles[audit.Target]
		if !ok {
			return errors.New("unknown pilot profile")
		}
		maximum = budget.Parallel
	} else if scope == "host" || scope == "host-profile" {
		item, err := s.findHost(ctx, audit.Target)
		if err != nil {
			return err
		}
		if item.Enrollment != "enrolled" {
			return errors.New("host must be enrolled")
		}
		if scope == "host" && item.Poll != nil {
			maximum = s.Pilot.RunnerSlots(item.Name, item.Poll.Resources.Parallel)
		}
		if scope == "host-profile" {
			if _, ok := s.Pilot.Profiles[profile]; !ok || item.Poll == nil || !slices.Contains(item.Poll.Resources.Profiles, profile) {
				return errors.New("profile is not advertised by this host")
			}
			maximum = s.Pilot.RunnerProfileSlots(item.Name, profile, item.Poll.Resources)
		}
	} else {
		return errors.New("invalid limit scope")
	}
	limits, err := parseLimits(r, maximum)
	if err != nil {
		return err
	}
	audit.Detail = scope + " " + profile + " " + limits.String()
	return s.Store.Change(ctx, audit, func(state *control.Settings) error {
		switch scope {
		case "profile":
			set(&state.Profiles, audit.Target, limits)
		case "host":
			set(&state.Hosts, audit.Target, limits)
		case "host-profile":
			profiles := maps.Clone(state.HostProfiles[audit.Target])
			if r.PostForm.Get("remove") == "true" {
				delete(profiles, profile)
			} else {
				set(&profiles, profile, limits)
			}
			set(&state.HostProfiles, audit.Target, profiles)
		}
		return nil
	})
}

func parseLimits(r *http.Request, maximum int) (control.Limits, error) {
	var limits control.Limits
	if value := r.PostForm.Get("parallel"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > maximum {
			return limits, fmt.Errorf("parallel limit must be between 0 and %d", maximum)
		}
		limits.Parallel = &n
	}
	var collected error
	number := func(name string) uint64 {
		if r.PostForm.Get(name) == "" {
			return 0
		}
		n, err := strconv.ParseUint(r.PostForm.Get(name), 10, 53)
		if err != nil {
			collected = fmt.Errorf("invalid %s", name)
		}
		return n
	}
	limits.ReserveCPU, limits.ReserveRAM, limits.ReserveDisk = int(number("cpu")), number("ram"), number("disk")
	limits.CacheBytes, limits.CacheHours = number("cache_bytes"), int(number("cache_hours"))
	if limits.ReserveCPU > 65536 || limits.CacheHours > 87600 {
		collected = errors.New("CPU or cache age limit exceeds supported range")
	}
	return limits, collected
}

func set[K comparable, V any](m *map[K]V, key K, v V) {
	if *m == nil {
		*m = make(map[K]V)
	}
	(*m)[key] = v
}

func clip(value string) string {
	runes := []rune(value)
	return string(runes[:min(len(runes), 240)])
}

func (s *Server) runner(w http.ResponseWriter, r *http.Request) {
	if s.Scheduler == nil {
		http.NotFound(w, r)
		return
	}
	items, err := s.Scheduler.History(r.Context(), r.URL.Query().Get("id"))
	if err != nil {
		http.Error(w, "history unavailable", http.StatusServiceUnavailable)
		return
	}
	if len(items) == 0 {
		http.NotFound(w, r)
		return
	}
	state, err := s.Store.Read(r.Context())
	if err != nil {
		http.Error(w, "operator settings unavailable", http.StatusServiceUnavailable)
		return
	}
	p := webui.New(r, "Assignment history", CSRF(r), s.Managed)
	webui.JSON(w, http.StatusOK, struct {
		webui.Page
		webui.Scheduling
		Items []github.AssignmentView
	}{p, webui.Scheduling{Pilot: true, Paused: state.StartsPaused}, items})
}
