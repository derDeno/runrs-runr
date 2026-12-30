package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
	"github.com/derDeno/runrs-runr/internal/host"
)

var (
	devVersion        = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+-dev\+g[0-9a-f]{12}$`)
	macRunnerArchive  = regexp.MustCompile(`^actions-runner-osx-arm64-[0-9]+\.[0-9]+\.[0-9]+\.tar\.gz$`)
	errNoRelease      = errors.New("no matching GitHub release for this controller build")
	errReleaseRequest = errors.New("could not load the controller release from GitHub")
	errReleaseAssets  = errors.New("missing or invalid host archives or SHA-256 checksums in the controller release")
)

type releaseAsset struct {
	Name, Digest string
}

type hostRelease struct {
	tag           string
	agent, runner releaseAsset
}

func resolveHostRelease(ctx context.Context, build buildinfo.Info, platform string) (hostRelease, error) {
	tag := build.ReleaseTag
	switch {
	case tag != "":
		if host.AgentArchive(tag, platform) == "" {
			return hostRelease{}, errNoRelease
		}
	case stableVersion.MatchString(build.Version):
		tag = "v" + build.Version
	case devVersion.MatchString(build.Version):
		tag = "runrs-runr-" + strings.Replace(build.Version, "+", "-", 1)
	default:
		return hostRelease{}, errNoRelease
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.github.com/repos/derDeno/runrs-runr/releases/tags/"+tag, nil)
	if err != nil {
		return hostRelease{}, err
	}
	client := http.Client{Timeout: 10 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return hostRelease{}, errReleaseRequest
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return hostRelease{}, errNoRelease
	}
	var release struct {
		Tag      string `json:"tag_name"`
		Revision string `json:"target_commitish"`
		Draft    bool
		Assets   []releaseAsset
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&release) != nil {
		return hostRelease{}, errReleaseRequest
	}
	if release.Draft || release.Tag != tag || (build.Revision != "" && release.Revision != build.Revision) {
		return hostRelease{}, errNoRelease
	}
	// Dev releases can reuse binaries from older builds. Select by asset name
	// within this release, never by the version reported by the agent binary.
	result := hostRelease{tag: tag}
	agent := host.AgentArchive(tag, platform)
	for _, asset := range release.Assets {
		switch {
		case asset.Name == agent:
			if result.agent.Name != "" {
				return hostRelease{}, errReleaseAssets
			}
			result.agent = asset
		case platform == "darwin-arm64" && macRunnerArchive.MatchString(asset.Name):
			if result.runner.Name != "" {
				return hostRelease{}, errReleaseAssets
			}
			result.runner = asset
		}
	}
	if !imageDigest.MatchString(result.agent.Digest) || (platform == "darwin-arm64" && !imageDigest.MatchString(result.runner.Digest)) {
		return hostRelease{}, errReleaseAssets
	}
	return result, nil
}
