package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type AppIdentity struct {
	Slug string
}

type AvailableInstallation struct {
	ID           int64
	Organization string
}

type AvailableRepository struct {
	Repository
	Private bool
}

type RunnerGroup struct {
	ID           int64
	Name         string
	Visibility   string
	AllowsPublic *bool
}

func InspectApp(ctx context.Context, credentials Credentials) (AppIdentity, []AvailableInstallation, error) {
	app, err := credentials.app()
	if err != nil {
		return AppIdentity{}, nil, err
	}
	client := newAPI(app, Installation{}, false)
	token, err := appJWT(app, time.Now())
	if err != nil {
		return AppIdentity{}, nil, err
	}
	var info AppIdentity
	if _, err := client.request(ctx, http.MethodGet, client.base+"/app", token, nil, &info); err != nil {
		if status, ok := err.(apiStatusError); ok && (status.code == http.StatusUnauthorized || status.code == http.StatusNotFound) {
			return info, nil, errors.New("GitHub could not verify the App with these credentials")
		}
		return info, nil, err
	}
	if !segment.MatchString(info.Slug) {
		return info, nil, errors.New("GitHub returned an invalid app slug")
	}
	type installation struct {
		ID          int64
		TargetType  string `json:"target_type"`
		Account     struct{ Login string }
		SuspendedAt *time.Time `json:"suspended_at"`
	}
	var installs []AvailableInstallation
	err = paginate(client.base+"/app/installations?per_page=100", func(endpoint string) (string, error) {
		var items []installation
		headers, err := client.request(ctx, http.MethodGet, endpoint, token, nil, &items)
		if err != nil {
			return "", err
		}
		for _, item := range items {
			if item.TargetType == "Organization" && item.SuspendedAt == nil && item.ID > 0 && segment.MatchString(item.Account.Login) {
				installs = append(installs, AvailableInstallation{item.ID, item.Account.Login})
			}
		}
		return nextLink(headers.Get("Link")), nil
	})
	return info, installs, err
}

func InspectInstallation(ctx context.Context, credentials Credentials, install AvailableInstallation) ([]AvailableRepository, []RunnerGroup, error) {
	app, err := credentials.app()
	if err != nil {
		return nil, nil, err
	}
	if install.ID <= 0 || !segment.MatchString(install.Organization) {
		return nil, nil, errors.New("The GitHub App connection for this organization is invalid.")
	}
	client := newAPI(app, Installation{ID: install.ID, Organization: install.Organization}, true)
	jwt, err := appJWT(app, time.Now())
	if err != nil {
		return nil, nil, err
	}
	query, _ := json.Marshal(map[string]any{"permissions": map[string]string{
		"actions": "read", "organization_self_hosted_runners": "write",
	}})
	// Discovery needs to list the repositories the installation already has.
	// Use a short-lived token and keep it out of the stored connection settings.
	var token installationToken
	if _, err := client.request(ctx, http.MethodPost, fmt.Sprintf("%s/app/installations/%d/access_tokens", client.base, install.ID), jwt, query, &token); err != nil {
		return nil, nil, err
	}
	if token.Value == "" || !token.Expires.After(time.Now()) {
		return nil, nil, errors.New("GitHub returned an empty or expired discovery token")
	}
	// The production token is downscoped to the chosen repositories.
	client.token = token
	var repos []AvailableRepository
	err = list(ctx, client, client.base+"/installation/repositories?per_page=100", "repositories", func(repo AvailableRepository) error {
		if repo.Private && repo.ID > 0 && segment.MatchString(repo.Name) {
			repos = append(repos, repo)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	var groups []RunnerGroup
	endpoint := fmt.Sprintf("%s/orgs/%s/actions/runner-groups?per_page=100", client.base, install.Organization)
	err = list(ctx, client, endpoint, "runner_groups", func(group struct {
		ID               int64
		Name, Visibility string
		AllowsPublic     *bool `json:"allows_public_repositories"`
	}) error {
		if group.ID > 0 && group.Visibility == "selected" && group.AllowsPublic != nil && !*group.AllowsPublic {
			groups = append(groups, RunnerGroup(group))
		}
		return nil
	})
	return repos, groups, err
}

func CheckRunnerGroup(ctx context.Context, spec ManagedApp, install Installation) error {
	app, err := spec.Credentials.app()
	if err != nil {
		return err
	}
	client := newAPI(app, install, true)
	expected := make(map[int64]bool)
	for _, repo := range install.Repositories {
		expected[repo.ID] = true
	}
	return verifyGroup(ctx, client, client.base+"/orgs/"+install.Organization+"/actions", expected)
}

func ExchangeManifest(ctx context.Context, name, code string) (Credentials, error) {
	if len(code) > 256 || !segment.MatchString(code) || !segment.MatchString(name) {
		return Credentials{}, errors.New("invalid GitHub App registration callback")
	}
	var response struct {
		ID       int64
		ClientID string `json:"client_id"`
		Key      string `json:"pem"`
		Secret   string `json:"webhook_secret"`
	}
	client := newAPI(App{}, Installation{}, false)
	_, err := client.request(ctx, http.MethodPost, client.base+"/app-manifests/"+url.PathEscape(code)+"/conversions", "", nil, &response)
	if err != nil {
		return Credentials{}, err
	}
	if response.ClientID == "" && response.ID > 0 {
		response.ClientID = fmt.Sprint(response.ID)
	}
	credentials := Credentials{name, response.ClientID, response.Key, strings.TrimSpace(response.Secret)}
	_, err = credentials.app()
	return credentials, err
}

func CreateRunnerGroup(ctx context.Context, credentials Credentials, install Installation, name string) (RunnerGroup, error) {
	var group RunnerGroup
	app, err := credentials.app()
	if err != nil {
		return group, err
	}
	var repositoryIDs []int64
	for _, repo := range install.Repositories {
		repositoryIDs = append(repositoryIDs, repo.ID)
	}
	client := newAPI(app, install, true)
	body, err := json.Marshal(map[string]any{
		"name": name, "visibility": "selected", "selected_repository_ids": repositoryIDs,
		"allows_public_repositories": false,
	})
	if err == nil {
		_, err = client.authenticated(ctx, http.MethodPost, client.base+"/orgs/"+install.Organization+"/actions/runner-groups", body, &group)
	}
	if err == nil && (group.ID <= 0 || group.Name != name) {
		err = errors.New("GitHub returned an unexpected runner group")
	}
	return group, err
}
