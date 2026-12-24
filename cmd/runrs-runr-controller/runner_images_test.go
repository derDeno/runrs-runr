package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/derDeno/runrs-runr/internal/host"
)

func TestCompatibleRunnerRegistry(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, test := range []struct {
		name, annotation, arch string
		want                   bool
	}{
		{"compatible", host.RunnerContract, "arm64", true},
		{"different contract", "999", "arm64", false},
		{"wrong architecture", host.RunnerContract, "amd64", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/token":
					if r.URL.Query().Get("scope") != "repository:derdeno/runrs-runr-general:pull" {
						t.Error("pull token has the wrong scope")
					}
					fmt.Fprint(w, `{"token":"test-token"}`)
				case "/v2/derdeno/runrs-runr-general/manifests/dev-runner-v" + host.RunnerContract:
					if r.Header.Get("Authorization") != "Bearer test-token" {
						t.Error("registry request omitted the pull token")
					}
					fmt.Fprintf(w, `{"annotations":{%q:%q},"manifests":[{"digest":%q,"platform":{"os":"linux","architecture":"arm64"}}]}`,
						host.RunnerContractLabel, test.annotation, digest)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			resolved, err := (runnerRegistryClient{server.URL, server.Client()}).resolve(t.Context(), "general", test.arch, "dev")
			if test.want {
				if err != nil || resolved != digest {
					t.Fatalf("resolved %q, error %v", resolved, err)
				}
			} else if err == nil {
				t.Fatalf("invalid index resolved to %q", resolved)
			}
		})
	}
}
