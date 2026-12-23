package main

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/admin"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

//go:embed setup.html
var setupHTML string

var setupTemplates = template.Must(template.New("setup").Funcs(template.FuncMap{"mib": func(b uint64) uint64 { return b >> 20 }}).Parse(setupHTML))
var setupName = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,47}$")
var setupAccount = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$")

type setupPage struct {
	Expired bool
	Minutes int
	Error   string
}

func (m *managedServer) bootstrap(w http.ResponseWriter, r *http.Request) {
	if r.TLS != nil {
		http.NotFound(w, r)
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
	if r.URL.Path != "/setup" || (r.Method != http.MethodGet && r.Method != http.MethodPost) {
		http.NotFound(w, r)
		return
	}
	if !localSetupOrigin(r) {
		http.Error(w, "Open setup at localhost on the published port, or use an SSH tunnel.", http.StatusForbidden)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active.Load() != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	remaining := time.Until(m.deadline)
	if remaining <= 0 {
		_ = os.Remove(filepath.Join(m.data, setupCodeFile))
		renderSetup(w, "bootstrap", setupPage{Expired: true}, http.StatusGone)
		return
	}
	page := setupPage{Minutes: int((remaining + time.Minute - 1) / time.Minute)}
	if r.Method == http.MethodGet {
		renderSetup(w, "bootstrap", page, http.StatusOK)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if r.ParseForm() != nil {
		http.Error(w, "invalid setup form", http.StatusBadRequest)
		return
	}
	hash := sha256.Sum256([]byte(strings.TrimSpace(r.PostForm.Get("code"))))
	if subtle.ConstantTimeCompare(hash[:], m.codeHash[:]) != 1 {
		page.Error = "The setup code does not match this controller start."
		renderSetup(w, "bootstrap", page, http.StatusForbidden)
		return
	}
	password := r.PostForm.Get("password")
	if len(password) < 12 || len(password) > 1024 || password != r.PostForm.Get("confirmation") {
		page.Error = "Enter the same password twice. Use at least 12 characters."
		renderSetup(w, "bootstrap", page, http.StatusBadRequest)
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
		http.Error(w, "Could not initialize credentials.", http.StatusInternalServerError)
		return
	}
	if !time.Now().Before(m.deadline) {
		_ = os.Remove(filepath.Join(m.data, setupCodeFile))
		renderSetup(w, "bootstrap", setupPage{Expired: true}, http.StatusGone)
		return
	}
	if err := m.apply(r.Context(), next, "initialize controller"); err != nil {
		m.log.Error("save initial controller configuration", "error", err)
		http.Error(w, "Could not save controller setup. Check that the volume is writable.", http.StatusInternalServerError)
		return
	}
	_ = os.Remove(filepath.Join(m.data, setupCodeFile))
	m.codeHash = [32]byte{}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func localSetupOrigin(r *http.Request) bool {
	origin, err := url.Parse("http://" + r.Host)
	if err != nil || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
		return false
	}
	ip := net.ParseIP(origin.Hostname())
	if origin.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return false
	}
	return r.Method != http.MethodPost || r.Header.Get("Origin") == origin.String()
}

func renderSetup(w http.ResponseWriter, name string, value any, status int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self' https://github.com")
	w.WriteHeader(status)
	_ = setupTemplates.ExecuteTemplate(w, name, value)
}

type setupAppView struct {
	Name, Slug, HookURL string
	Installations       []github.Installation
}
type setupView struct {
	CSRF, AdminOrigin, AgentOrigin, WebhookOrigin, Error string
	Revision, Parallel                                   int
	Apps                                                 []setupAppView
	Hosts                                                map[string]managedHost
	Profiles                                             map[string]scheduler.Profile
	Groups                                               map[int64]string
	SelectedApp                                          string
	SelectedInstallation                                 github.AvailableInstallation
	Installations                                        []github.AvailableInstallation
	Repositories                                         []github.AvailableRepository
	RunnerGroups                                         []github.RunnerGroup
}

func (m *managedServer) view(r *http.Request) setupView {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg := m.config
	view := setupView{
		CSRF: admin.CSRF(r), Revision: m.revision, AdminOrigin: cfg.AdminOrigin,
		AgentOrigin: cfg.AgentOrigin, WebhookOrigin: cfg.WebhookOrigin,
		Hosts: cfg.Hosts, Profiles: cfg.Profiles, Parallel: cfg.Parallel, Groups: cfg.Groups,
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
					view.Error = err.Error()
				}
			}
			renderSetup(w, "configuration", view, http.StatusOK)
		}
	case http.MethodPost:
		if err := m.change(w, r); err != nil {
			view := m.view(r)
			view.Error = err.Error()
			renderSetup(w, "configuration", view, http.StatusBadRequest)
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
	switch action := r.PostForm.Get("action"); action {
	case "manifest":
		return m.beginManifest(w, r)
	case "bundle":
		return m.downloadBundle(w, r)
	case "app":
		credentials := github.Credentials{
			Name: value(r, "name"), ClientID: value(r, "client_id"), PrivateKey: value(r, "private_key"), WebhookSecret: value(r, "webhook_secret"),
		}
		if err := m.addApp(r, credentials, revision(r)); err != nil {
			return err
		}
		http.Redirect(w, r, "/admin/configuration?app="+url.QueryEscape(credentials.Name), http.StatusSeeOther)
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
		case "network":
			err = updateNetwork(r, &next)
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
		if err := m.apply(r.Context(), next, action); err != nil {
			return err
		}
	}
	http.Redirect(w, r, "/admin/configuration", http.StatusSeeOther)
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
	for _, field := range []struct {
		Name   string
		Target *string
	}{
		{"admin_origin", &next.AdminOrigin}, {"agent_origin", &next.AgentOrigin}, {"webhook_origin", &next.WebhookOrigin},
	} {
		addr := strings.TrimRight(value(r, field.Name), "/")
		if addr != "" {
			parsed, err := url.Parse(addr)
			if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
				parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery {
				return errors.New("enter an HTTPS address with an optional port and no path")
			}
		}
		*field.Target = addr
	}
	parallel, err := strconv.Atoi(value(r, "parallel"))
	if err != nil || (parallel != 1 && parallel != 2) {
		return errors.New("select one or two parallel jobs per Linux host")
	}
	next.Parallel = parallel
	return nil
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
		if (profile == "macos") != (platform == "darwin-arm64") || (profile == "android" && platform != "linux-amd64") {
			return errors.New("select macOS only on Apple silicon and Android only on Linux x64")
		}
	}
	if next.AgentOrigin == "" {
		return errors.New("save the private agent HTTPS address first")
	}
	h := managedHost{Platform: platform, Profiles: profiles, TrustedDocker: value(r, "docker") == "true"}
	if platform == "darwin-arm64" {
		h.Accounts = make(map[int64]string)
		used := make(map[string]bool)
		for _, app := range next.Apps {
			for _, install := range app.Installations {
				account := value(r, "account_"+strconv.FormatInt(install.ID, 10))
				if account == "" {
					continue
				}
				if !setupAccount.MatchString(account) || used[account] {
					return errors.New("enter a distinct standard macOS account for each selected organization")
				}
				used[account], h.Accounts[install.ID] = true, account
			}
		}
		if len(h.Accounts) == 0 {
			return errors.New("connect a GitHub organization and enter its macOS CI account")
		}
	}
	next.Hosts[name] = h
	return nil
}
