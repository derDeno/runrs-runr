package github

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/derDeno/runner-runner/internal/control"
)

func TestPilotScopesJITAndVerifiesExactGroupAndLabels(t *testing.T) {
	ctx := t.Context()
	settings := testSettings()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	settings.Apps[0].key = key
	o := openTestObserver(t, filepath.Join(t.TempDir(), "jobs.db"), settings)
	p, err := o.Pilot([]int64{10}, []string{"general"})
	if err != nil {
		t.Fatal(err)
	}
	const root = "/orgs/example-alpha/actions"
	var foreignRepo, defaults atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/installations/10/access_tokens":
			var body struct {
				Repos       []int64           `json:"repository_ids"`
				Permissions map[string]string `json:"permissions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Repos) != 1 || body.Repos[0] != 20 ||
				body.Permissions["organization_self_hosted_runners"] != "write" || body.Permissions["actions"] != "read" {
				t.Errorf("unexpected pilot token scope: %+v, %v", body, err)
			}
			fmt.Fprintf(w, `{"token":"test","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		case root + "/runner-groups/1":
			fmt.Fprint(w, `{"id":1,"visibility":"selected","allows_public_repositories":false}`)
		case root + "/runner-groups/1/repositories":
			if foreignRepo.Load() {
				fmt.Fprint(w, `{"repositories":[{"id":21,"full_name":"example-alpha/other","private":true}]}`)
			} else {
				fmt.Fprint(w, `{"repositories":[{"id":20,"full_name":"example-alpha/demo","private":true}]}`)
			}
		case root + "/runners/generate-jitconfig":
			var body struct {
				Name   string
				Group  int64 `json:"runner_group_id"`
				Labels []string
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost ||
				body.Name != "rr-test" || body.Group != 1 || len(body.Labels) != 1 || body.Labels[0] != "rr-general" {
				t.Errorf("unexpected JIT request: %+v, %v", body, err)
			}
			w.WriteHeader(201)
			if defaults.Load() {
				fmt.Fprint(w, `{"runner":{"id":80,"name":"rr-test","labels":[{"name":"rr-general"},{"name":"self-hosted"}]},"encoded_jit_config":"dGVzdA=="}`)
			} else {
				fmt.Fprint(w, `{"runner":{"id":80,"name":"rr-test","labels":[{"name":"rr-general"}]},"encoded_jit_config":"dGVzdA=="}`)
			}
		default:
			t.Errorf("unexpected API endpoint %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	p.clients[10].base, p.clients[10].client = server.URL, server.Client()
	if err := p.VerifyGroup(ctx, 10); err != nil {
		t.Fatal(err)
	}
	foreignRepo.Store(true)
	if err := p.VerifyGroup(ctx, 10); err == nil {
		t.Fatal("runner group with a foreign repository was accepted")
	}
	result, err := p.Create(ctx, 10, "rr-test", "general")
	if err != nil || result.Runner.ID != 80 || result.JIT != "dGVzdA==" {
		t.Fatalf("unexpected JIT result: %v", err)
	}
	defaults.Store(true)
	result, err = p.Create(ctx, 10, "rr-test", "general")
	if err == nil || result.JIT != "" {
		t.Fatal("runner with broad default labels was accepted")
	}
}

func TestQueueFiltersLegacyLabelsAndRecheckCannotReopenCompletedJob(t *testing.T) {
	ctx := t.Context()
	o := openTestObserver(t, filepath.Join(t.TempDir(), "jobs.db"), testSettings())
	p, err := o.Pilot([]int64{10}, []string{"general"})
	if err != nil {
		t.Fatal(err)
	}
	repo := Repository{ID: 20, Name: "demo"}
	for _, job := range []githubJob{
		{ID: 30, RunID: 50, Labels: []string{"rr-general"}, Status: "queued"},
		{ID: 31, RunID: 51, Labels: []string{"rr-general", "self-hosted"}, Status: "queued"},
		{ID: 32, RunID: 52, Labels: []string{"self-hosted", "linux"}, Status: "queued"},
	} {
		if row, ok := o.settings.observe(10, repo, job); ok {
			if err := o.store.observe(ctx, row); err != nil {
				t.Fatal(err)
			}
		}
	}
	queue, err := p.Queue(ctx)
	if err != nil || len(queue) != 1 || queue[0].Job != 30 {
		t.Fatalf("unexpected pilot queue: %+v, %v", queue, err)
	}
	finished, _ := o.settings.observe(10, repo, githubJob{ID: 30, RunID: 50, Status: "completed",
		Labels: []string{"rr-general"}, RunnerID: 80})
	if err := o.store.observe(ctx, finished); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":30,"run_id":50,"labels":["rr-general"],"status":"queued"}`)
	}))
	defer server.Close()
	client := p.clients[10]
	client.base, client.client = server.URL, server.Client()
	client.token = installationToken{Value: "test", Expires: time.Now().Add(time.Hour)}
	if live, err := p.Recheck(ctx, queue[0]); live || err != nil {
		t.Fatalf("stale REST response resurrected a completed job: %t, %v", live, err)
	}
	job, err := p.Assigned(ctx, 10, 80)
	if err != nil || job.ID != 30 || !job.Finished {
		t.Fatalf("missing actual job association: %+v, %v", job, err)
	}
}

func TestOperatorCanSelectAnotherConfiguredInstallationAndRepository(t *testing.T) {
	ctx := t.Context()
	path := t.TempDir()
	settings := testSettings()
	settings.Apps[0].Installations = append(settings.Apps[0].Installations, Installation{
		ID: 11, Organization: "example-bravo", RunnerGroupID: 2,
		Repositories: []Repository{{ID: 21, Name: "demo"}},
	})
	o := openTestObserver(t, filepath.Join(path, "jobs.db"), settings)
	operator, err := control.Open(ctx, filepath.Join(path, "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer operator.Close()
	o.SetOperator(operator)
	p, err := o.Pilot([]int64{10}, []string{"general"})
	if err != nil {
		t.Fatal(err)
	}
	for _, connection := range o.Connections() {
		repo := connection.Repositories[0]
		data, ok := o.settings.observe(connection.ID, repo, githubJob{ID: repo.ID, RunID: repo.ID, Labels: []string{"rr-general"}, Status: "queued"})
		if !ok {
			t.Fatal("configured job not recognized")
		}
		if err := o.store.observe(ctx, data); err != nil {
			t.Fatal(err)
		}
	}
	queue, err := p.Queue(ctx)
	if err != nil || len(queue) != 1 || queue[0].Installation != 10 {
		t.Fatalf("unexpected default pilot queue: %+v, %v", queue, err)
	}
	err = operator.Change(ctx, control.Audit{Actor: "operator", Action: "select"}, func(settings *control.Settings) error {
		settings.PilotEnabled = map[int64]bool{11: true}
		settings.ExcludedRepos = map[string]bool{control.RepositoryKey(10, 20): true}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	queue, err = p.Queue(ctx)
	if err != nil || len(queue) != 1 || queue[0].Installation != 11 {
		t.Fatalf("operator selection did not affect new starts: %+v, %v", queue, err)
	}
}
