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
	Fresh, Draining bool
}

type limitView struct {
	Scope, Name, Profile string
	Limits               control.Limits
}

var adminPages = map[string]string{
	"/admin": "Settings", "/admin/hosts": "Hosts", "/admin/audit": "Audit log",
	"/admin/appearance": "Appearance", "/admin/github": "GitHub access",
	"/admin/scheduling": "Scheduling", "/admin/limits": "Resource limits",
}

type managementPage struct {
	webui.Page
	Failed                      bool
	ControllerBuild             buildinfo.Info
	Notice, Invitation, Command string
	Pilot, Paused, HasHosts     bool
	Connections                 []connectionView
	Hosts                       []hostView
	Limits                      []limitView
	History                     []control.Audit
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	var notice string
	switch r.URL.Query().Get("notice") {
	case "saved":
		notice = "Settings saved"
	case "verified":
		notice = "GitHub App repository metadata and Actions access verified"
	}
	s.management(w, r, r.URL.Path, notice, "", "")
}

func (s *Server) management(w http.ResponseWriter, r *http.Request, path, notice, invitation, command string) {
	ctx := r.Context()
	state, err := s.Store.Read(ctx)
	if err != nil {
		http.Error(w, "operator settings unavailable", http.StatusServiceUnavailable)
		return
	}
	data := managementPage{
		ControllerBuild: buildinfo.Current(),
		Page:            webui.New(r, adminPages[path], CSRF(r), s.Managed),
		Failed:          r.Method == http.MethodPost && invitation == "",
		Notice:          notice, Invitation: invitation, Command: command,
		Pilot: s.Scheduler != nil, Paused: state.StartsPaused, HasHosts: s.Hosts != nil,
	}
	for _, connection := range s.Observer.Connections() {
		entry := connectionView{Connection: connection, State: state.Installation(connection.ID),
			Pilot: s.pilotEnabled(state, connection.ID)}
		for _, repo := range connection.Repositories {
			entry.Repos = append(entry.Repos, repositoryView{Repository: repo, Selected: !state.ExcludedRepos[control.RepositoryKey(connection.ID, repo.ID)]})
		}
		data.Connections = append(data.Connections, entry)
	}
	if s.Hosts != nil && (path == "/admin/hosts" || path == "/admin/limits") {
		hosts, err := s.Hosts.List(ctx)
		if err != nil {
			http.Error(w, "host registry unavailable", http.StatusServiceUnavailable)
			return
		}
		for _, item := range hosts {
			data.Hosts = append(data.Hosts, hostView{item, item.Poll != nil && time.Since(item.SeenAt) <= 15*time.Second, state.DrainingHosts[item.Name]})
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
	for _, profile := range s.Pilot.ProfileNames() {
		data.Limits = append(data.Limits, limitView{Scope: "profile", Name: profile, Limits: state.Profiles[profile]})
	}
	if path == "/admin/audit" {
		data.History, err = s.Store.History(ctx, 40)
		if err != nil {
			http.Error(w, "audit log unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	s.render(w, data.Page, "manage", data)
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
	case "pause", "resume":
		path = "/admin/scheduling"
		err = s.Store.Change(ctx, audit, func(state *control.Settings) error {
			state.StartsPaused = action == "pause"
			return nil
		})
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
	case "invite", "approve", "revoke", "drain", "accept jobs":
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
		s.management(w, r, path, clip(err.Error()), "", "")
		return
	}
	if invitation != "" {
		s.management(w, r, path, "Invitation expires in 15 minutes. Transfer the code securely to the host.", invitation, command)
		return
	}
	notice := "saved"
	if action == "test connection" {
		notice = "verified"
	}
	http.Redirect(w, r, path+"?notice="+notice, http.StatusSeeOther)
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
	return 0, github.Connection{}, errors.New("unknown or unconfigured installation")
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
			return errors.New("pause the installation and wait for its reservations to clear before disconnecting")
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
				return errors.New("repository is outside the configured installation")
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
						return errors.New("an installation for this organization is already selected for the pilot")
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
	if audit.Action == "drain" || audit.Action == "accept jobs" {
		if _, err := s.findHost(ctx, name); err != nil {
			return "", err
		}
		return "", s.Store.Change(ctx, audit, func(state *control.Settings) error {
			set(&state.DrainingHosts, name, audit.Action == "drain")
			return nil
		})
	}
	if audit.Action == "revoke" {
		item, err := s.findHost(ctx, name)
		if err != nil {
			return "", err
		}
		state, err := s.Store.Read(ctx)
		if err != nil {
			return "", err
		}
		if item.Enrollment == "enrolled" && !state.DrainingHosts[name] {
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
		if item.Poll != nil {
			for _, status := range item.Poll.Statuses {
				if status.Phase != host.Cleaned && status.Phase != host.Rejected {
					return "", errors.New("host has an unfinished local assignment")
				}
			}
		}
	}
	audit.Detail = "requested"
	if err := s.Store.Record(ctx, audit); err != nil {
		return "", err
	}
	var invite string
	var err error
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
			maximum = min(max(1, item.Poll.Resources.Parallel), s.Pilot.ParallelPerHost)
		}
		if scope == "host-profile" {
			if _, ok := s.Pilot.Profiles[profile]; !ok || item.Poll == nil || !slices.Contains(item.Poll.Resources.Profiles, profile) {
				return errors.New("profile is not advertised by this host")
			}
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
			return limits, fmt.Errorf(webui.Translate(webui.Language(r), "parallel limit must be between 0 and %d"), maximum)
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
	p := webui.New(r, "Assignment history", CSRF(r), s.Managed)
	s.render(w, p, "runner", struct {
		webui.Page
		Items []github.AssignmentView
	}{p, items})
}
