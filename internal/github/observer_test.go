package github

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/webui"
)

func testSettings() Settings {
	return Settings{
		password: "test-password",
		interval: time.Second,
		Profiles: map[string]string{"general": "rr-general"},
		Apps: []App{{
			Name: "test-app", ClientID: "test-client", secret: []byte("test-secret"),
			Installations: []Installation{{
				ID: 10, Organization: "example-alpha", RunnerGroupID: 1,
				Repositories: []Repository{{ID: 20, Name: "demo"}},
			}},
		}},
	}
}

func TestWebhookPersistsAcrossRestartAndIsIdempotent(t *testing.T) {
	ctx := t.Context()
	settings := testSettings()
	path := filepath.Join(t.TempDir(), "jobs.db")
	o := openTestObserver(t, path, settings)
	webhook := o.WebhookHandler()
	for _, tc := range []struct {
		delivery, status string
		id, repo         int
		valid            bool
		want             int
	}{
		{"bad-signature", "queued", 10, 20, false, 401},
		{"blocked-repo", "queued", 10, 21, true, 403},
		{"blocked-install", "queued", 11, 20, true, 403},
		{"initial", "completed", 10, 20, true, 202},
		{"initial", "queued", 10, 20, true, 202},
		{"late", "queued", 10, 20, true, 202},
	} {
		payload := fmt.Sprintf(`{"action":%q,"installation":{"id":%d},"repository":{"id":%d},"organization":{"login":"Example-Alpha"},
			"workflow_job":{"id":30,"run_id":50,"run_attempt":2,"name":"Build <demo>","labels":["RR-General"],"status":%q}}`,
			tc.status, tc.id, tc.repo, tc.status)
		rec := httptest.NewRecorder()
		webhook.ServeHTTP(rec, webhookRequest(tc.delivery, payload, tc.valid))
		if rec.Code != tc.want {
			t.Fatalf("%s: got %d: %s", tc.delivery, rec.Code, rec.Body.String())
		}
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	o = openTestObserver(t, path, settings)
	for range 2 {
		if more, err := o.store.processNext(ctx, settings); !more || err != nil {
			t.Fatalf("expected persisted delivery, got %v, %v", more, err)
		}
	}
	if more, err := o.store.processNext(ctx, settings); more || err != nil {
		t.Fatalf("unexpected additional delivery: %v, %v", more, err)
	}
	assertStates(t, o, completed)

	req := httptest.NewRequest(http.MethodGet, "/api/jobs", nil)
	page, err := o.Queue(req, webui.New(req, "Job queue", "", false))
	raw, encodeErr := json.Marshal(page)
	if err != nil || encodeErr != nil || !strings.Contains(string(raw), `Build \u003cdemo\u003e`) || !strings.Contains(string(raw), "/actions/runs/50/job/30") || !strings.Contains(string(raw), `"State":"Completed"`) {
		t.Fatalf("unexpected dashboard response: %s, %v", raw, err)
	}
	req = httptest.NewRequest("GET", "/api/jobs?status=Queued", nil)
	page, err = o.Queue(req, webui.New(req, "Job queue", "", false))
	if err != nil || len(page.Jobs) != 0 {
		t.Error("job status filter missing")
	}
	for _, path := range []string{"/", "/readyz", "/simulation/claim"} {
		rec := httptest.NewRecorder()
		o.WebhookHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("webhook listener exposes %s", path)
		}
	}
}

func TestReconciliationFindsMissingEventsAndKeepsTerminalState(t *testing.T) {
	ctx := t.Context()
	settings := testSettings()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	settings.Apps[0].key = key
	o := openTestObserver(t, filepath.Join(t.TempDir(), "jobs.db"), settings)

	const repo = "/repos/example-alpha/demo"
	const job = `"id":30,"run_id":50,"name":"Build","labels":["rr-general"]`
	var tokens, phase atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/app/installations/10/access_tokens" {
			if r.Method != http.MethodPost || !verifyJWT(key, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) {
				t.Error("invalid App JWT")
				w.WriteHeader(401)
				return
			}
			var body struct {
				Repos       []int64           `json:"repository_ids"`
				Permissions map[string]string `json:"permissions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil ||
				len(body.Repos) != 1 || body.Repos[0] != 20 || len(body.Permissions) != 1 || body.Permissions["actions"] != "read" {
				t.Errorf("installation token scope = %+v, %v", body, err)
			}
			tokens.Add(1)
			fmt.Fprintf(w, `{"token":"installation-test-token","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
			return
		}
		if r.Header.Get("Authorization") != "Bearer installation-test-token" {
			w.WriteHeader(401)
			return
		}
		origin := "http://" + r.Host
		switch r.URL.Path {
		case repo:
			fmt.Fprint(w, `{"id":20}`)
		case repo + "/actions/runs":
			switch {
			case r.URL.Query().Get("status") == "in_progress":
				fmt.Fprint(w, `{"workflow_runs":[]}`)
			case r.URL.Query().Get("page") == "2":
				fmt.Fprint(w, `{"workflow_runs":[{"id":50,"run_attempt":2}]}`)
			default:
				w.Header().Set("Link", "<"+origin+repo+`/actions/runs?status=queued&page=2>; rel="next"`)
				fmt.Fprint(w, `{"workflow_runs":[]}`)
			}
		case repo + "/actions/runs/50/attempts/2/jobs":
			if r.URL.Query().Get("page") == "2" {
				fmt.Fprint(w, `{"jobs":[{`+job+`,"status":"queued"}]}`)
			} else {
				w.Header().Set("Link", "<"+origin+repo+`/actions/runs/50/attempts/2/jobs?page=2>; rel="next"`)
				fmt.Fprint(w, `{"jobs":[]}`)
			}
		case repo + "/actions/jobs/30":
			if phase.Load() == 1 {
				fmt.Fprint(w, `{"id":30,"run_id":50,"status":"completed","conclusion":"success"}`)
				return
			}
			w.WriteHeader(404)
		default:
			t.Errorf("unexpected GitHub request %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	app := settings.Apps[0]
	client := &api{base: server.URL, client: server.Client(), app: app, installation: app.Installations[0]}
	if err := o.syncInstallation(ctx, client); err != nil {
		t.Fatal(err)
	}
	assertStates(t, o, queued)
	if err := o.syncInstallation(ctx, client); err == nil {
		t.Fatal("expected open-job lookup failure")
	}
	assertStates(t, o, queued)
	phase.Store(1)
	if err := o.syncInstallation(ctx, client); err != nil {
		t.Fatal(err)
	}
	assertStates(t, o, completed)
	page, err := o.dashboard(ctx)
	if err != nil || len(page.Jobs) != 1 || page.Jobs[0].Conclusion != "success" ||
		page.Jobs[0].Attempt != 2 || len(page.Sync) != 1 || page.Sync[0].App != "test-app" ||
		page.Sync[0].Installation != 10 || page.Sync[0].LastSuccess == "Pending" || tokens.Load() != 1 {
		t.Fatalf("unexpected dashboard or token count: %+v, %v, %d", page, err, tokens.Load())
	}
}

func TestDashboardExplainsGitHubAccessForQueuedJobs(t *testing.T) {
	ctx := t.Context()
	path := t.TempDir()
	o := openTestObserver(t, filepath.Join(path, "jobs.db"), testSettings())
	operator, err := control.Open(ctx, filepath.Join(path, "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer operator.Close()
	o.SetOperator(operator)
	o.SetPlacementView(func(context.Context) (map[JobKey]Placement, error) { return nil, nil })
	job := observation{InstallationID: 10, RepositoryID: 20, JobID: 30, RunID: 50, Profile: "general", State: queued}
	if err := o.store.observe(ctx, job); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		access   string
		excluded bool
		want     string
	}{
		{control.Paused, false, "GitHub access for this organization is paused"},
		{control.Disconnected, false, "This organization is disconnected from the GitHub App"},
		{control.Active, true, "This repository is excluded"},
		{control.Active, false, "Outside the pilot routing targets"},
	} {
		err := operator.Change(ctx, control.Audit{Actor: "admin", Action: "connection"}, func(s *control.Settings) error {
			s.Installations = map[int64]string{10: tc.access}
			s.ExcludedRepos = map[string]bool{control.RepositoryKey(10, 20): tc.excluded}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		page, err := o.dashboard(ctx)
		if err != nil || len(page.Jobs) != 1 || page.Jobs[0].Waiting.Reason != tc.want {
			t.Fatalf("want %q, got %+v, %v", tc.want, page.Jobs, err)
		}
	}
}

func TestRateLimitDelaysOnlyAffectedInstallation(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") == "Bearer limited" {
			w.Header().Set("Retry-After", "90")
			w.WriteHeader(429)
			return
		}
		fmt.Fprint(w, "{}")
	}))
	defer server.Close()
	a := api{client: server.Client()}
	b := api{client: server.Client()}
	ctx := t.Context()
	for range 2 {
		var output map[string]any
		if _, err := a.request(ctx, http.MethodGet, server.URL, "limited", nil, &output); err == nil {
			t.Fatal("expected rate limit")
		}
	}
	var output map[string]any
	if _, err := b.request(ctx, http.MethodGet, server.URL, "other", nil, &output); err != nil || requests.Load() != 2 {
		t.Fatalf("unexpected effects across installations: %v, %d requests", err, requests.Load())
	}
}

func verifyJWT(key *rsa.PrivateKey, token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	return err == nil && rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature) == nil
}

func openTestObserver(t *testing.T, path string, settings Settings) *Observer {
	t.Helper()
	o, err := Open(t.Context(), path, settings, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = o.Close() })
	return o
}

func webhookRequest(delivery, payload string, valid bool) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/webhooks/github/test-app", strings.NewReader(payload))
	mac := hmac.New(sha256.New, []byte("test-secret"))
	mac.Write([]byte(payload))
	signature := hex.EncodeToString(mac.Sum(nil))
	if !valid {
		signature = strings.Repeat("0", sha256.Size*2)
	}
	req.Header.Set("X-Hub-Signature-256", "sha256="+signature)
	req.Header.Set("X-GitHub-Event", "workflow_job")
	req.Header.Set("X-GitHub-Delivery", delivery)
	return req
}

func assertStates(t *testing.T, o *Observer, expected jobState) {
	t.Helper()
	page, err := o.dashboard(t.Context())
	if err != nil || len(page.Jobs) != 1 || page.Jobs[0].State != expected {
		t.Fatalf("expected one job in %s, got %+v, %v", expected, page, err)
	}
}
