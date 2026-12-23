package github

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/derDeno/runrs-runr/internal/control"
)

type Demand struct {
	Installation int64
	Repository   int64
	Job          int64
	Organization string
	Profile      string
	QueuedAt     int64
}

type ActualJob struct {
	Repository, ID int64
	Finished       bool
}

type Runner struct {
	ID     int64
	Name   string
	Status string
	Busy   bool
	Labels []struct{ Name string }
}

type Registration struct {
	Runner Runner
	JIT    string `json:"encoded_jit_config"`
}

// Pilot uses separate installation tokens so observer-only deployments retain read-only access.
// The scheduler calls these clients serially.
type Pilot struct {
	observer *Observer
	clients  map[int64]*api
	defaults map[int64]bool
}

func (o *Observer) Pilot(installations []int64, profiles []string) (*Pilot, error) {
	p := &Pilot{observer: o, clients: map[int64]*api{}, defaults: map[int64]bool{}}
	for _, profile := range profiles {
		label := strings.ToLower(o.settings.Profiles[profile])
		if !strings.HasPrefix(label, "rr-") || len(label) <= 3 {
			return nil, fmt.Errorf("pilot profile %q needs a dedicated rr- label", profile)
		}
	}
	organizations := map[string]bool{}
	for _, id := range installations {
		for _, app := range o.settings.Apps {
			for _, install := range app.Installations {
				if install.ID != id {
					continue
				}
				name := strings.ToLower(install.Organization)
				if organizations[name] {
					return nil, fmt.Errorf("pilot needs one installation per organization")
				}
				organizations[name] = true
				p.defaults[id] = true
			}
		}
		if !p.defaults[id] {
			return nil, fmt.Errorf("unknown pilot installation %d", id)
		}
	}
	for _, app := range o.settings.Apps {
		for _, install := range app.Installations {
			p.clients[install.ID] = newAPI(app, install, true)
		}
	}
	return p, nil
}

func (p *Pilot) Queue(ctx context.Context) ([]Demand, error) {
	policy, err := p.observer.operator.Read(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := p.observer.store.db.QueryContext(ctx, `
		SELECT installation_id, repository_id, job_id, profile, queued_at FROM github_jobs
		WHERE state = 1 AND pilot_target = 1 ORDER BY queued_at, job_id, repository_id, installation_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Demand
	for rows.Next() {
		var job Demand
		if err := rows.Scan(&job.Installation, &job.Repository, &job.Job, &job.Profile, &job.QueuedAt); err != nil {
			return nil, err
		}
		client := p.clients[job.Installation]
		enabled, changed := policy.PilotEnabled[job.Installation]
		if !changed {
			enabled = p.defaults[job.Installation]
		}
		if client != nil && enabled && policy.Schedules(job.Installation, job.Repository) &&
			allowedRepo(client.installation, job.Repository) != nil {
			job.Organization = client.installation.Organization
			result = append(result, job)
		}
	}
	return result, rows.Err()
}

func allowedRepo(install Installation, id int64) *Repository {
	for _, repo := range install.Repositories {
		if repo.ID == id {
			return &repo
		}
	}
	return nil
}

func (p *Pilot) client(installation int64) (*api, string, error) {
	client := p.clients[installation]
	if client == nil {
		return nil, "", fmt.Errorf("installation %d is outside the pilot", installation)
	}
	return client, client.base + "/orgs/" + client.installation.Organization + "/actions", nil
}

func (p *Pilot) Recheck(ctx context.Context, job Demand) (bool, error) {
	client, _, err := p.client(job.Installation)
	if err != nil {
		return false, err
	}
	repo := allowedRepo(client.installation, job.Repository)
	if repo == nil {
		return false, errors.New("repository is outside the pilot")
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/actions/jobs/%d", client.base, client.installation.Organization, repo.Name, job.Job)
	var current githubJob
	if _, err := client.get(ctx, endpoint, &current); err != nil {
		return false, err
	}
	if current.ID != job.Job {
		return false, errors.New("GitHub returned an unexpected job")
	}
	observed, ok := p.observer.settings.observe(job.Installation, *repo, current)
	if !ok {
		// A completed job can have empty labels if it never acquired a runner.
		if current.Status == "completed" && len(current.Labels) == 0 {
			current.Labels = []string{p.observer.settings.Profiles[job.Profile]}
			observed, ok = p.observer.settings.observe(job.Installation, *repo, current)
		}
		if !ok {
			return false, errors.New("job no longer reports a configured pilot target")
		}
	}
	if err := p.observer.store.observe(ctx, observed); err != nil {
		return false, err
	}
	var state jobState
	var eligible bool
	var profile string
	err = p.observer.store.db.QueryRowContext(ctx, `SELECT state, pilot_target, profile FROM github_jobs
		WHERE installation_id = ? AND repository_id = ? AND job_id = ?`, job.Installation, job.Repository, job.Job).
		Scan(&state, &eligible, &profile)
	return state == queued && eligible && profile == job.Profile, err
}

func (p *Pilot) Assigned(ctx context.Context, installation, runner int64) (ActualJob, error) {
	var job ActualJob
	var state jobState
	err := p.observer.store.db.QueryRowContext(ctx, `SELECT repository_id, job_id, state FROM github_jobs
		WHERE installation_id = ? AND runner_id = ? AND state >= 2 ORDER BY state DESC, job_id DESC LIMIT 1`,
		installation, runner).Scan(&job.Repository, &job.ID, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return ActualJob{}, nil
	}
	job.Finished = state == completed
	return job, err
}

func (p *Pilot) VerifyGroup(ctx context.Context, installation int64) error {
	client, root, err := p.client(installation)
	if err != nil {
		return err
	}
	policy, err := p.observer.operator.Read(ctx)
	if err != nil {
		return err
	}
	if policy.Installation(installation) != control.Active {
		return errors.New("installation is paused or disconnected")
	}
	expected := make(map[int64]bool)
	for _, repo := range client.installation.Repositories {
		if policy.Observes(installation, repo.ID) {
			expected[repo.ID] = true
		}
	}
	return verifyGroup(ctx, client, root, expected)
}

func verifyGroup(ctx context.Context, client *api, root string, expected map[int64]bool) error {
	route := fmt.Sprintf("%s/runner-groups/%d", root, client.installation.RunnerGroupID)
	var group struct {
		ID           int64
		Visibility   string
		AllowsPublic *bool `json:"allows_public_repositories"`
	}
	if _, err := client.get(ctx, route, &group); err != nil {
		return err
	}
	if group.ID != client.installation.RunnerGroupID || group.Visibility != "selected" ||
		group.AllowsPublic == nil || *group.AllowsPublic {
		return errors.New("pilot runner group must use selected repositories and disallow public repositories")
	}
	type remoteRepo struct {
		ID       int64
		Name     string
		Private  bool
		FullName string `json:"full_name"`
	}
	var selected []int64
	err := list(ctx, client, route+"/repositories?per_page=100", "repositories", func(remote remoteRepo) error {
		repo := allowedRepo(client.installation, remote.ID)
		if repo == nil || !expected[remote.ID] || !remote.Private ||
			!strings.EqualFold(remote.FullName, client.installation.Organization+"/"+repo.Name) {
			return errors.New("runner group grants access outside the private pilot repositories")
		}
		selected = append(selected, remote.ID)
		return nil
	})
	if err != nil {
		return err
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i] < selected[j] })
	if len(expected) == 0 || len(selected) != len(expected) {
		return errors.New("runner group repository list differs from the pilot allowlist")
	}
	for i := 1; i < len(selected); i++ {
		if selected[i-1] == selected[i] {
			return errors.New("runner group reported duplicate repository IDs")
		}
	}
	return nil
}

func (p *Pilot) Create(ctx context.Context, installation int64, name, profile string) (Registration, error) {
	client, root, err := p.client(installation)
	if err != nil {
		return Registration{}, err
	}
	label := p.observer.settings.Profiles[profile]
	body, err := json.Marshal(map[string]any{
		"name": name, "runner_group_id": client.installation.RunnerGroupID,
		"labels": []string{label}, "work_folder": "_work",
	})
	if err != nil {
		return Registration{}, err
	}
	var registration Registration
	if _, err := client.authenticated(ctx, http.MethodPost, root+"/runners/generate-jitconfig", body, &registration); err != nil {
		return Registration{}, err
	}
	runner := registration.Runner
	if runner.ID <= 0 || runner.Name != name || registration.JIT == "" ||
		len(runner.Labels) != 1 || !strings.EqualFold(runner.Labels[0].Name, label) {
		return Registration{}, errors.New("JIT returned an unexpected runner identity or labels")
	}
	return registration, nil
}

func (p *Pilot) Find(ctx context.Context, installation int64, name string) (Runner, error) {
	client, root, err := p.client(installation)
	if err != nil {
		return Runner{}, err
	}
	var match Runner
	err = list(ctx, client, root+"/runners?per_page=100&name="+url.QueryEscape(name), "runners", func(runner Runner) error {
		if runner.Name == name {
			if match.ID != 0 || runner.ID <= 0 {
				return errors.New("runner name did not identify one registration")
			}
			match = runner
		}
		return nil
	})
	return match, err
}

func (p *Pilot) Runner(ctx context.Context, installation, id int64, name string) (Runner, error) {
	client, root, err := p.client(installation)
	if err != nil {
		return Runner{}, err
	}
	var result Runner
	_, err = client.get(ctx, fmt.Sprintf("%s/runners/%d", root, id), &result)
	if status, ok := err.(apiStatusError); ok && status.code == http.StatusNotFound {
		result, err = p.Find(ctx, installation, name)
		if err == nil && result.ID == 0 {
			return Runner{}, nil
		}
	}
	if err == nil && (result.ID != id || result.Name != name) {
		return Runner{}, errors.New("runner ID no longer matches the reservation")
	}
	return result, err
}

func (p *Pilot) Drain(ctx context.Context, installation, id int64) error {
	client, root, err := p.client(installation)
	if err != nil {
		return err
	}
	var labels struct {
		Labels []struct{ Name string }
	}
	_, err = client.authenticated(ctx, http.MethodDelete, fmt.Sprintf("%s/runners/%d/labels", root, id), nil, &labels)
	if err == nil && len(labels.Labels) != 0 {
		return errors.New("drained runner still has routing labels")
	}
	return err
}

func (p *Pilot) Delete(ctx context.Context, installation, id int64) error {
	client, root, err := p.client(installation)
	if err != nil {
		return err
	}
	_, err = client.authenticated(ctx, http.MethodDelete, fmt.Sprintf("%s/runners/%d", root, id), nil, nil)
	if status, ok := err.(apiStatusError); ok && status.code == http.StatusNotFound {
		return nil
	}
	return err
}
