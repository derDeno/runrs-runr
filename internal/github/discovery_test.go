package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"strings"
	"testing"
)

type discoveryTransport func(*http.Request) (*http.Response, error)

func (f discoveryTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestManagedAppDiscoveryAndSafeRunnerGroup(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	privateKey := string(pem.EncodeToMemory(&pem.Block{
		Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key),
	}))
	token := "fixture-installation"
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	http.DefaultTransport = discoveryTransport(func(req *http.Request) (*http.Response, error) {
		t.Helper()
		var body string
		switch req.Method + " " + req.URL.Path {
		case "POST /app-manifests/test-code/conversions":
			if req.Header.Get("Authorization") != "" {
				t.Fatal("manifest conversion attached authentication")
			}
			value, _ := json.Marshal(map[string]string{"client_id": "test-client", "pem": privateKey, "webhook_secret": "fixture"})
			body = string(value)
		case "GET /app":
			body = `{"slug":"runrs-test"}`
		case "GET /app/installations":
			body = `[{"id":42,"target_type":"Organization","account":{"login":"test-org"}},{"id":43,"target_type":"User","account":{"login":"test-user"}}]`
		case "POST /app/installations/42/access_tokens":
			if len(strings.Split(strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "), ".")) != 3 {
				t.Fatal("installation token exchange did not use an App JWT")
			}
			body = `{"token":"fixture-installation","expires_at":"2099-01-01T00:00:00Z"}`
		case "GET /installation/repositories":
			body = `{"repositories":[{"id":7,"name":"private-ci","private":true},{"id":8,"name":"public","private":false}]}`
		case "GET /orgs/test-org/actions/runner-groups":
			body = `{"runner_groups":[{"id":8,"name":"open","visibility":"all","allows_public_repositories":true},{"id":9,"name":"dedicated","visibility":"selected","allows_public_repositories":false}]}`
		case "POST /orgs/test-org/actions/runner-groups":
			var group struct {
				Name, Visibility string
				Public           bool    `json:"allows_public_repositories"`
				Repositories     []int64 `json:"selected_repository_ids"`
			}
			if err := json.NewDecoder(req.Body).Decode(&group); err != nil || group.Public || group.Visibility != "selected" ||
				group.Name != "dedicated" || len(group.Repositories) != 1 || group.Repositories[0] != 7 {
				t.Fatalf("unexpected runner group request %+v, error %v", group, err)
			}
			if req.Header.Get("Authorization") != "Bearer "+token {
				t.Fatal("runner group was not created with its installation token")
			}
			body = `{"id":9,"name":"dedicated","visibility":"selected","allows_public_repositories":false}`
		case "GET /orgs/test-org/actions/runner-groups/9":
			body = `{"id":9,"visibility":"selected","allows_public_repositories":false}`
		case "GET /orgs/test-org/actions/runner-groups/9/repositories":
			body = `{"repositories":[{"id":7,"name":"private-ci","full_name":"test-org/private-ci","private":true}]}`
		default:
			t.Fatalf("unexpected GitHub request %s %s", req.Method, req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})
	ctx := context.Background()
	credentials, err := ExchangeManifest(ctx, "runrs-test", "test-code")
	if err != nil {
		t.Fatal(err)
	}
	info, installs, err := InspectApp(ctx, credentials)
	if err != nil || info.Slug != "runrs-test" || len(installs) != 1 || installs[0].ID != 42 {
		t.Fatalf("app discovery: %+v %+v %v", info, installs, err)
	}
	repos, groups, err := InspectInstallation(ctx, credentials, installs[0])
	if err != nil || len(repos) != 1 || repos[0].ID != 7 || len(groups) != 1 || groups[0].ID != 9 {
		t.Fatalf("organization discovery: %+v %+v %v", repos, groups, err)
	}
	install := Installation{ID: 42, Organization: "test-org", Repositories: []Repository{repos[0].Repository}}
	group, err := CreateRunnerGroup(ctx, credentials, install, "dedicated")
	if err != nil {
		t.Fatal(err)
	}
	install.RunnerGroupID = group.ID
	if err := CheckRunnerGroup(ctx, ManagedApp{Credentials: credentials}, install); err != nil {
		t.Fatal(err)
	}
}
