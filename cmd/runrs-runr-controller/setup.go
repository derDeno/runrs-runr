package main

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/derDeno/runrs-runr/internal/admin"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/scheduler"
	"github.com/derDeno/runrs-runr/internal/webui"
)

var setupName = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,47}$")
var setupAccount = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$")

const minAdminPasswordLength = 6

type setupPage struct {
	webui.Page
	Expired     bool
	Minutes     int
	MinPassword int
}

func (m *managedServer) bootstrap(w http.ResponseWriter, r *http.Request) {
	if r.TLS != nil {
		http.NotFound(w, r)
		return
	}
	webui.Headers(w)
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/static/") {
		webui.Static().ServeHTTP(w, r)
		return
	}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/assets/") {
		webui.Assets.ServeHTTP(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/readyz" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.URL.Path == "/" || r.URL.Path == "/login" || r.URL.Path == "/admin/configuration" {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	if r.URL.Path == "/setup" && r.Method == http.MethodGet {
		webui.Index(w, r)
		return
	}
	if r.URL.Path != "/api/setup" || (r.Method != http.MethodGet && r.Method != http.MethodPost) {
		http.NotFound(w, r)
		return
	}
	if !admin.ValidHTTPOrigin(r) {
		http.Error(w, "Open the controller at its published address before submitting setup.", http.StatusForbidden)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active.Load() != nil {
		webui.Navigate(w, "/login")
		return
	}
	ui := webui.New(r, "Create administrator account", "", true)
	remaining := time.Until(m.deadline)
	if remaining <= 0 {
		webui.JSON(w, http.StatusGone, setupPage{Page: ui, Expired: true})
		return
	}
	page := setupPage{
		Page:        ui,
		Minutes:     int((remaining + time.Minute - 1) / time.Minute),
		MinPassword: minAdminPasswordLength,
	}
	if r.Method == http.MethodGet {
		webui.JSON(w, http.StatusOK, page)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if r.ParseForm() != nil {
		page.Notice, page.NoticeError = "Invalid setup form.", true
		webui.JSON(w, http.StatusBadRequest, page)
		return
	}
	password := r.PostForm.Get("password")
	if utf8.RuneCountInString(password) < minAdminPasswordLength || len(password) > 1024 || password != r.PostForm.Get("confirmation") {
		page.Notice, page.NoticeError = "Enter the same password twice and check the minimum length.", true
		webui.JSON(w, http.StatusBadRequest, page)
		return
	}
	next := defaultConfig()
	next.Salt = make([]byte, 32)
	rand.Read(next.Salt)
	var err error
	next.Password, err = pbkdf2.Key(sha256.New, password, next.Salt, 600_000, 32)
	if err == nil {
		next.CACert, next.CAKey, err = host.CreateAuthority()
	}
	if err != nil {
		m.log.Error("initialize controller credentials", "error", err)
		page.Notice, page.NoticeError = "Could not initialize credentials.", true
		webui.JSON(w, http.StatusInternalServerError, page)
		return
	}
	if !time.Now().Before(m.deadline) {
		webui.JSON(w, http.StatusGone, setupPage{Page: ui, Expired: true})
		return
	}
	if err := m.apply(r.Context(), next, "initialize controller"); err != nil {
		m.log.Error("save initial controller configuration", "error", err)
		page.Notice, page.NoticeError = "Could not save controller setup. Check that the volume is writable.", true
		webui.JSON(w, http.StatusInternalServerError, page)
		return
	}
	webui.Navigate(w, "/login?notice=account-created")
}

type setupAppView struct {
	Name, Slug, HookURL string
	Installations       []github.Installation
}
type linuxProfileView struct {
	AMD64Only, Sudo, Docker bool
}

type setupView struct {
	Infrastructure *vmView      `json:",omitempty"`
	Pools          pool.Catalog `json:",omitempty"`
	webui.Page
	webui.Scheduling
	AdminOrigin, AgentOrigin, WebhookOrigin string
	AdminAccess                             string
	Revision, Parallel                      int
	Apps                                    []setupAppView
	Hosts                                   map[string]managedHost
	AgentActions                            map[string]string `json:",omitempty"`
	Profiles                                map[string]scheduler.Profile
	LinuxProfiles                           map[string]linuxProfileView
	Groups                                  map[int64]string
	SelectedApp                             string
	HostName                                string
	Host                                    managedHost
	SelectedInstallation                    github.AvailableInstallation
	Installations                           []github.AvailableInstallation
	Repositories                            []github.AvailableRepository
	RunnerGroups                            []github.RunnerGroup
}

func setupSection(r *http.Request) string {
	if r.URL.Query().Has("app") || r.URL.Query().Get("action") == "manifest" || r.URL.Query().Has("code") {
		return "github"
	}
	if strings.HasPrefix(r.PostForm.Get("action"), "infra-") {
		return "infrastructure"
	}
	switch r.PostForm.Get("action") {
	case "app", "connect", "manifest", "remove-app":
		return "github"
	case "host", "bundle", "installer", "upgrade agent":
		return "hosts"
	case "profile":
		return "profiles"
	case "network":
		return "network"
	}
	switch section := r.URL.Query().Get("section"); section {
	case "github", "hosts", "profiles", "verify", "infrastructure":
		return section
	}
	return "network"
}

func (m *managedServer) view(r *http.Request) setupView {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg := m.config
	title := map[string]string{"infrastructure": "Infrastructure", "network": "Network", "github": "GitHub Apps", "hosts": "Host setup", "profiles": "Runner profiles", "verify": "Test workflow"}[setupSection(r)]
	view := setupView{
		Page:     webui.New(r, title, admin.CSRF(r), true),
		Revision: m.revision, AdminOrigin: cfg.AdminOrigin,
		AgentOrigin: cfg.AgentOrigin, WebhookOrigin: cfg.WebhookOrigin,
		Hosts: cfg.Hosts, Profiles: cfg.Profiles, Parallel: cfg.Parallel, Groups: cfg.Groups,
		LinuxProfiles: make(map[string]linuxProfileView),
	}
	if setupSection(r) == "infrastructure" {
		view.Infrastructure = m.infrastructure(r.Context())
		if r.URL.Query().Get("tab") == "nodes" {
			view.Infrastructure.Nodes = m.nodes(r.Context())
			view.Infrastructure.NodeLimits = m.config.limits()
		}
		if r.URL.Query().Get("tab") == "monitoring" {
			view.Infrastructure.Monitoring = m.monitor(r.Context(), r.URL.Query().Get("hours"), view.Infrastructure.Thresholds)
		}
		if r.URL.Query().Get("tab") == "diagnostics" {
			view.Infrastructure.Diagnostics = m.diagnostics(r.Context(), r.URL.Query())
		}
		if view.Infrastructure.RestoreLocked {
			if policy, err := m.policy.Read(r.Context()); err == nil {
				view.Scheduling.Paused = policy.StartsPaused
			}
		}
	}
	if r.URL.Query().Get("action") == "vm-pools" {
		view.Pools = cfg.Pools
	}
	for name, spec := range linuxProfiles {
		execution := spec.local.Linux()
		view.LinuxProfiles[name] = linuxProfileView{AMD64Only: spec.amd64Only, Sudo: execution.Sudo, Docker: execution.Docker}
	}
	if active := m.active.Load(); active != nil && active.hasActive != nil {
		if policy, err := m.policy.Read(r.Context()); err == nil {
			view.Scheduling = webui.Scheduling{Pilot: true, Paused: policy.StartsPaused}
		} else {
			view.Notice, view.NoticeError = "operator settings unavailable", true
		}
	}
	switch {
	case cfg.ShareAdminOrigin:
		view.AdminAccess = "shared"
	case cfg.AdminOrigin != "":
		view.AdminAccess = "separate"
	default:
		view.AdminAccess = "direct"
	}
	if setupSection(r) == "hosts" && m.registry != nil {
		hosts, err := m.registry.List(r.Context())
		if err != nil {
			view.Notice, view.NoticeError = "host registry unavailable", true
		}
		view.AgentActions = make(map[string]string)
		for _, item := range hosts {
			if _, configured := cfg.Hosts[item.Name]; !configured || item.Enrollment != "enrolled" {
				continue
			}
			view.AgentActions[item.Name] = "upgrade"
			if item.Poll != nil && item.Poll.UpdatePlatform() != "" {
				view.AgentActions[item.Name] = "update"
			}
		}
	}
	if name := r.URL.Query().Get("host"); name != "" {
		if saved, ok := cfg.Hosts[name]; ok {
			view.HostName, view.Host = name, saved
		}
	}
	for _, app := range cfg.Apps {
		hook := ""
		if cfg.WebhookOrigin != "" {
			hook = cfg.WebhookOrigin + "/webhooks/github/" + app.Name
		}
		view.Apps = append(view.Apps, setupAppView{app.Name, app.Slug, hook, app.Installations})
	}
	return view
}

func (m *managedServer) configure(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/admin/cache" {
		m.cachePage(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	switch r.Method {
	case http.MethodGet:
		switch {
		case r.URL.Query().Get("action") == "manifest" || (r.URL.Query().Has("code") && r.URL.Query().Has("state")):
			m.finishManifest(w, r)
		default:
			view := m.view(r)
			if name := r.URL.Query().Get("app"); name != "" {
				if err := m.inspect(r, name, &view); err != nil {
					view.Notice, view.NoticeError = err.Error(), true
				}
			}
			webui.JSON(w, http.StatusOK, view)
		}
	case http.MethodPost:
		if err := m.change(w, r); err != nil {
			view := m.view(r)
			view.Notice, view.NoticeError = err.Error(), true
			webui.JSON(w, http.StatusBadRequest, view)
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (m *managedServer) findApp(name string) (managedApp, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, app := range m.config.Apps {
		if app.Name == name {
			return app, true
		}
	}
	return managedApp{}, false
}

func (m *managedServer) inspect(r *http.Request, name string, view *setupView) error {
	app, ok := m.findApp(name)
	if !ok {
		return errors.New("unknown GitHub App")
	}
	_, installs, err := github.InspectApp(r.Context(), app.Credentials)
	if err != nil {
		return err
	}
	view.SelectedApp, view.Installations = name, installs
	for _, install := range installs {
		if strconv.FormatInt(install.ID, 10) != r.URL.Query().Get("installation") {
			continue
		}
		view.SelectedInstallation = install
		view.Repositories, view.RunnerGroups, err = github.InspectInstallation(r.Context(), app.Credentials, install)
		return err
	}
	return nil
}

func (m *managedServer) change(w http.ResponseWriter, r *http.Request) error {
	if strings.HasPrefix(value(r, "action"), "infra-") {
		return m.infrastructureChange(w, r)
	}
	redirect := "/admin/configuration?section=" + setupSection(r) + "&notice=saved"
	switch action := r.PostForm.Get("action"); action {
	case "manifest":
		return m.beginManifest(w, r)
	case "bundle", "installer", "upgrade agent":
		return m.hostSetup(w, r, action)
	case "app":
		credentials := github.Credentials{
			Name: value(r, "name"), ClientID: value(r, "client_id"), PrivateKey: value(r, "private_key"), WebhookSecret: value(r, "webhook_secret"),
		}
		if err := m.addApp(r, credentials, revision(r)); err != nil {
			return err
		}
		webui.Navigate(w, "/admin/configuration?app="+url.QueryEscape(credentials.Name)+"&notice=saved")
		return nil
	case "connect":
		if err := m.connect(r); err != nil {
			return err
		}
	default:
		m.mu.Lock()
		defer m.mu.Unlock()
		next, err := m.copyConfig(revision(r))
		if err != nil {
			return err
		}
		switch action {
		case "vm-pool":
			err = updatePool(r, &next)
		case "network":
			err = updateNetwork(r, &next)
		case "remove-app":
			err = removeApp(&next, value(r, "app"))
			redirect = "/admin/configuration?section=github&notice=app-removed"
		case "profile":
			err = updateProfile(r, &next)
		case "host":
			err = updateHost(r, &next)
		default:
			return errors.New("unknown configuration action")
		}
		if err != nil {
			return err
		}
		if origin := next.adminOrigin(); action == "network" && origin != "" && origin != m.config.adminOrigin() && !admin.LocalHTTPAccess(r) {
			redirect = origin + redirect
		}
		if err := m.apply(r.Context(), next, action); err != nil {
			return err
		}
	}
	webui.Navigate(w, redirect)
	return nil
}

func revision(r *http.Request) int {
	value, err := strconv.Atoi(r.PostForm.Get("revision"))
	if err != nil {
		return -1
	}
	return value
}

func value(r *http.Request, key string) string { return strings.TrimSpace(r.PostForm.Get(key)) }

func updateNetwork(r *http.Request, next *managedConfig) error {
	controllerOrigin, err := networkOrigin(value(r, "controller_origin"))
	if err != nil {
		return err
	}
	agentOrigin, err := networkOrigin(value(r, "agent_origin"))
	if err != nil {
		return err
	}
	var adminOrigin string
	access := value(r, "admin_access")
	switch access {
	case "shared", "direct":
	case "separate":
		adminOrigin, err = networkOrigin(value(r, "admin_origin"))
		if err != nil {
			return err
		}
		if adminOrigin == "" {
			return errors.New("enter a separate administrator HTTPS address")
		}
	default:
		return errors.New("select an administrator access mode")
	}
	parallel, err := strconv.Atoi(value(r, "parallel"))
	if err != nil || parallel < 1 || parallel > host.MaxRunnerSlots {
		return errors.New("choose between 1 and 64 runner slots per Linux host")
	}
	next.WebhookOrigin = controllerOrigin
	next.AgentOrigin = agentOrigin
	next.ShareAdminOrigin = access == "shared"
	next.AdminOrigin = adminOrigin
	next.Parallel = parallel
	return nil
}

func networkOrigin(address string) (string, error) {
	addr := strings.TrimRight(address, "/")
	if addr == "" {
		return "", nil
	}
	parsed, err := url.Parse(addr)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery {
		return "", errors.New("enter an HTTPS address with an optional port and no path")
	}
	parsed.Host = strings.ToLower(parsed.Host)
	if parsed.Port() == "443" {
		parsed.Host = strings.TrimSuffix(parsed.Host, ":443")
	}
	return parsed.String(), nil
}

func updateProfile(r *http.Request, next *managedConfig) error {
	name := value(r, "name")
	if _, ok := next.Profiles[name]; !ok {
		return errors.New("unknown runner profile")
	}
	cpu, _ := strconv.Atoi(value(r, "cpus"))
	ram, _ := strconv.ParseUint(value(r, "ram_mib"), 10, 32)
	disk, _ := strconv.ParseUint(value(r, "disk_mib"), 10, 32)
	parallel, _ := strconv.Atoi(value(r, "profile_parallel"))
	if cpu < 1 || cpu > 256 || ram < 128 || disk == 0 || parallel < 1 || parallel > 64 {
		return errors.New("set CPU, memory, free disk and a positive parallel job limit")
	}
	if linuxProfiles[name].local.Linux().Docker && ram<<20 < host.MinDockerMemory {
		return errors.New("Docker profiles need at least 256 MiB for runner and daemon combined")
	}
	next.Profiles[name] = scheduler.Profile{CPUs: cpu, MemoryBytes: ram << 20, MinFreeBytes: disk << 20, Parallel: parallel}
	return nil
}

func updateHost(r *http.Request, next *managedConfig) error {
	name, platform := value(r, "name"), value(r, "platform")
	profiles := r.PostForm["profiles"]
	if !setupName.MatchString(name) || len(profiles) == 0 || (platform != "linux-amd64" && platform != "linux-arm64" && platform != "darwin-arm64") {
		return errors.New("enter a host name and select its platform and profiles")
	}
	for i, profile := range profiles {
		if _, ok := next.Profiles[profile]; !ok || slices.Contains(profiles[:i], profile) {
			return errors.New("select each supported profile once")
		}
		spec, linux := linuxProfiles[profile]
		if !(linux && spec.supports(platform)) && !(profile == "macos" && platform == "darwin-arm64") {
			return errors.New("select macOS only on Apple silicon and Android only on Linux x64")
		}
	}
	if next.AgentOrigin == "" {
		return errors.New("save the agent HTTPS address first")
	}
	h := managedHost{Platform: platform, Profiles: profiles}
	if slots := value(r, "host_parallel"); slots != "" {
		n, err := strconv.Atoi(slots)
		if platform == "darwin-arm64" || err != nil || n < 1 || n > host.MaxRunnerSlots {
			return errors.New("choose between 1 and 64 runner slots per Linux host")
		}
		h.Parallel = n
	}
	h.ProfileSlots = make(map[string]int)
	for _, profile := range profiles {
		n := 1
		if raw := value(r, "slots_"+profile); raw != "" {
			var err error
			n, err = strconv.Atoi(raw)
			if err != nil || n < 1 || n > h.runnerSlots(next.Parallel) {
				return errors.New("profile slots must be between 1 and the host limit")
			}
		}
		h.ProfileSlots[profile] = n
	}
	for profile, n := range h.ProfileSlots {
		budget := next.Profiles[profile]
		if n > budget.Parallel && value(r, "raise_"+profile) == "true" {
			budget.Parallel = n
			next.Profiles[profile] = budget
		}
	}
	if platform == "darwin-arm64" {
		h.Accounts = make(map[int64]string)
		used := make(map[string]bool)
		for _, app := range next.Apps {
			for _, install := range app.Installations {
				account := value(r, "account_"+strconv.FormatInt(install.ID, 10))
				if account == "" {
					continue
				}
				if !setupAccount.MatchString(account) || used[strings.ToLower(account)] {
					return errors.New("enter a distinct standard macOS account for each selected organization")
				}
				used[strings.ToLower(account)], h.Accounts[install.ID] = true, account
			}
		}
		if len(h.Accounts) == 0 {
			return errors.New("connect a GitHub organization and enter its macOS CI account")
		}
	}
	next.Hosts[name] = h
	return nil
}
