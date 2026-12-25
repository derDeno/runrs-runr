package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/derDeno/runrs-runr/internal/admin"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/webui"
)

type manifestRequest struct {
	Name, CSRF string
	Revision   int
	Expires    time.Time
}

func (m *managedServer) beginManifest(w http.ResponseWriter, r *http.Request) error {
	name := value(r, "name")
	if !setupName.MatchString(name) {
		return errors.New("use a lowercase app name with letters, digits and hyphens")
	}
	view := m.view(r)
	if view.Revision != revision(r) {
		return errors.New("configuration changed; reload this page")
	}
	if view.WebhookOrigin == "" {
		return errors.New("save the controller HTTPS address before creating a GitHub App")
	}
	if _, exists := m.findApp(name); exists {
		return errors.New("an app with this name is already connected")
	}
	org := value(r, "owner")
	target := "https://github.com/settings/apps/new"
	if org != "" {
		if !setupName.MatchString(org) {
			return errors.New("enter a valid GitHub organization login")
		}
		target = "https://github.com/organizations/" + org + "/settings/apps/new"
	}
	origin := r.Header.Get("Origin") // Already verified by the administrator handler.
	payload, err := json.Marshal(map[string]any{
		"name": name, "url": view.WebhookOrigin,
		"hook_attributes":     map[string]any{"url": view.WebhookOrigin + "/webhooks/github/" + name, "active": true},
		"redirect_url":        origin + "/admin/configuration?action=manifest",
		"public":              value(r, "multi_org") == "true",
		"default_events":      []string{"workflow_job"},
		"default_permissions": map[string]string{"actions": "read", "organization_self_hosted_runners": "write"},
	})
	if err != nil {
		return err
	}
	state := rand.Text()
	m.manifestMu.Lock()
	for key, existing := range m.manifests {
		if time.Now().After(existing.Expires) || existing.CSRF == view.CSRF {
			delete(m.manifests, key)
		}
	}
	m.manifests[state] = manifestRequest{name, view.CSRF, view.Revision, time.Now().Add(15 * time.Minute)}
	m.manifestMu.Unlock()
	view.Page = webui.New(r, "Create a GitHub App", view.CSRF, true)
	webui.JSON(w, http.StatusOK, struct {
		setupView
		Target, Manifest string
	}{view, target + "?state=" + state, string(payload)})
	return nil
}

func (m *managedServer) finishManifest(w http.ResponseWriter, r *http.Request) {
	key, code := r.URL.Query().Get("state"), r.URL.Query().Get("code")
	m.manifestMu.Lock()
	pending, ok := m.manifests[key]
	valid := ok && time.Now().Before(pending.Expires) && pending.CSRF == admin.CSRF(r) && code != ""
	if valid {
		delete(m.manifests, key)
	}
	m.manifestMu.Unlock()
	var err error
	if valid {
		var credentials github.Credentials
		credentials, err = github.ExchangeManifest(r.Context(), pending.Name, code)
		if err == nil {
			err = m.addApp(r, credentials, pending.Revision)
		}
	} else {
		err = errors.New("GitHub App registration expired or belongs to a different admin session")
	}
	if err != nil {
		view := m.view(r)
		view.Notice, view.NoticeError = err.Error(), true
		webui.JSON(w, http.StatusBadRequest, view)
		return
	}
	webui.Navigate(w, "/admin/configuration?app="+pending.Name+"&notice=saved")
}

func (m *managedServer) addApp(r *http.Request, credentials github.Credentials, version int) error {
	if !setupName.MatchString(credentials.Name) {
		return errors.New("use a lowercase app name with letters, digits and hyphens")
	}
	info, _, err := github.InspectApp(r.Context(), credentials)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next, err := m.copyConfig(version)
	if err != nil {
		return err
	}
	for i, app := range next.Apps {
		if app.Name == credentials.Name {
			if app.Slug != info.Slug {
				return errors.New("choose a new name to connect a different GitHub App")
			}
			next.Apps[i].Credentials = credentials
			return m.apply(r.Context(), next, "update GitHub App credentials")
		}
	}
	next.Apps = append(next.Apps, managedApp{ManagedApp: github.ManagedApp{Credentials: credentials}, Slug: info.Slug})
	return m.apply(r.Context(), next, "connect GitHub App")
}

func removeApp(cfg *managedConfig, name string) error {
	for i, app := range cfg.Apps {
		if app.Name != name {
			continue
		}
		for _, install := range app.Installations {
			delete(cfg.Groups, install.ID)
			for _, host := range cfg.Hosts {
				delete(host.Accounts, install.ID)
			}
		}
		cfg.Apps = slices.Delete(cfg.Apps, i, i+1)
		return nil
	}
	return errors.New("unknown GitHub App")
}

func (m *managedServer) connect(r *http.Request) error {
	name, selected := value(r, "app"), value(r, "installation")
	app, ok := m.findApp(name)
	if !ok {
		return errors.New("unknown GitHub App")
	}
	_, installs, err := github.InspectApp(r.Context(), app.Credentials)
	if err != nil {
		return err
	}
	var target github.AvailableInstallation
	for _, install := range installs {
		if strconv.FormatInt(install.ID, 10) == selected {
			target = install
			break
		}
	}
	if target.ID == 0 {
		return errors.New("install the app in the GitHub organization first")
	}
	repos, groups, err := github.InspectInstallation(r.Context(), app.Credentials, target)
	if err != nil {
		return err
	}
	wanted := make(map[string]bool)
	for _, id := range r.PostForm["repositories"] {
		wanted[id] = true
	}
	connection := github.Installation{ID: target.ID, Organization: target.Organization}
	for _, repo := range repos {
		if wanted[strconv.FormatInt(repo.ID, 10)] {
			connection.Repositories = append(connection.Repositories, repo.Repository)
		}
	}
	if len(connection.Repositories) == 0 || len(connection.Repositories) != len(wanted) {
		return errors.New("select at least one private repository accessible to this installation")
	}

	var group github.RunnerGroup
	for _, item := range groups {
		if strconv.FormatInt(item.ID, 10) == value(r, "group") {
			group = item
			break
		}
	}
	create := value(r, "group") == "create"
	if create && !setupName.MatchString(value(r, "group_name")) {
		return errors.New("choose a lowercase runner group name with letters, digits and hyphens")
	}
	if !create && group.ID == 0 {
		return errors.New("choose a private runner group or create one for the selected repositories")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next, err := m.copyConfig(revision(r))
	if err != nil {
		return err
	}
	if err := m.mayConfigure(r.Context()); err != nil {
		return err
	}
	for _, other := range next.Apps {
		for _, install := range other.Installations {
			if install.Organization == target.Organization && (other.Name != name || install.ID != target.ID) {
				return errors.New("this organization is already connected")
			}
		}
	}
	if create {
		group, err = github.CreateRunnerGroup(r.Context(), app.Credentials, connection, value(r, "group_name"))
		if err != nil {
			return err
		}
	}
	connection.RunnerGroupID = group.ID
	if err := github.CheckRunnerGroup(r.Context(), app.ManagedApp, connection); err != nil {
		return err
	}
	for i, spec := range next.Apps {
		if spec.Name != name {
			continue
		}
		var updated []github.Installation
		for _, install := range spec.Installations {
			if install.ID != target.ID {
				updated = append(updated, install)
			}
		}
		next.Apps[i].Installations = append(updated, connection)
	}
	next.Groups[connection.ID] = group.Name
	return m.apply(r.Context(), next, "configure GitHub organization")
}
