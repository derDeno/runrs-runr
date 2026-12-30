package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
	"github.com/derDeno/runrs-runr/internal/host"
)

const runnerRegistry = "https://ghcr.io"

var stableVersion = regexp.MustCompile("^[0-9]+[.][0-9]+[.][0-9]+$")
var imageDigest = regexp.MustCompile("^sha256:[a-f0-9]{64}$")

type runnerRegistryClient struct {
	base   string
	client *http.Client
}

func runnerChannel(build buildinfo.Info) string {
	if strings.HasPrefix(build.ReleaseTag, "v") || (build.ReleaseTag == "" && stableVersion.MatchString(build.Version)) {
		return "stable"
	}
	return "dev"
}

func compatibleRunnerImage(ctx context.Context, profile, arch string) (string, error) {
	channel := runnerChannel(buildinfo.Current())
	registry := runnerRegistryClient{runnerRegistry, &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	digest, err := registry.resolve(ctx, profile, arch, channel)
	if err != nil {
		return "", fmt.Errorf("resolve compatible %s runner for linux/%s: %w", profile, arch, err)
	}
	return "ghcr.io/derdeno/runrs-runr-" + profile + "@" + digest, nil
}

func (c runnerRegistryClient) resolve(ctx context.Context, profile, arch, channel string) (string, error) {
	switch profile {
	case "linux", "general", "android":
	default:
		return "", errors.New("unknown runner profile")
	}
	repository := "derdeno/runrs-runr-" + profile
	query := url.Values{"service": {"ghcr.io"}, "scope": {"repository:" + repository + ":pull"}}
	var token struct {
		Value string `json:"token"`
	}
	if err := c.get(ctx, "/token?"+query.Encode(), "", "", &token); err != nil {
		return "", err
	}
	if token.Value == "" {
		return "", errors.New("the registry did not return a pull token")
	}
	var index struct {
		Annotations map[string]string
		Manifests   []struct {
			Digest   string
			Platform struct{ OS, Architecture string }
		}
	}
	tag := channel + "-runner-v" + host.RunnerContract
	if err := c.get(ctx, "/v2/"+repository+"/manifests/"+tag, token.Value, "application/vnd.oci.image.index.v1+json", &index); err != nil {
		return "", err
	}
	if index.Annotations[host.RunnerContractLabel] != host.RunnerContract {
		return "", errors.New("the registry image index has an incompatible runner contract")
	}
	found := ""
	for _, entry := range index.Manifests {
		if entry.Platform.OS == "linux" && entry.Platform.Architecture == arch {
			if found != "" || !imageDigest.MatchString(entry.Digest) {
				return "", errors.New("the registry returned an invalid platform manifest")
			}
			found = entry.Digest
		}
	}
	if found == "" {
		return "", errors.New("no compatible platform image is published")
	}
	return found, nil
}

func (c runnerRegistryClient) get(ctx context.Context, path, token, accept string, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	res, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("registry request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound && strings.Contains(path, "/manifests/") {
		return errors.New("no runner image has been published for this compatibility contract")
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("registry returned HTTP %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(result)
}
