package main

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
	"github.com/derDeno/runrs-runr/internal/host"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (f releaseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestHostRelease(t *testing.T) {
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	const revision = "123456abcdef123456abcdef123456abcdef1234"
	const dev = "1.2.3-dev+g123456abcdef"
	const pre = "runrs-runr-1.2.3-dev-g123456abcdef"
	const mac = "darwin-arm64"
	const runner = "actions-runner-osx-arm64-2.339.1.tar.gz"
	digest := "sha256:" + strings.Repeat("a", 64)
	amd := releaseAsset{"runrs-runr-agent-linux-amd64-latest.tar.gz", digest}
	arm := releaseAsset{"runrs-runr-agent-linux-arm64-dev.tar.gz", digest}
	apple := releaseAsset{"runrs-runr-agent-darwin-arm64-dev.tar.gz", digest}
	for _, tc := range []struct {
		version, tag, platform string
		assets                 []releaseAsset
		want                   error
	}{
		{"1.2.3", "v1.2.3", "linux-amd64", []releaseAsset{amd, arm}, nil},
		{dev, pre, "linux-arm64", []releaseAsset{arm, apple}, nil},
		{dev, pre, mac, []releaseAsset{apple, {runner, digest}}, nil},
		{dev, pre, mac, []releaseAsset{apple}, errReleaseAssets},
		{dev, pre, mac, []releaseAsset{apple, {runner, digest}, {runner, digest}}, errReleaseAssets},
		{dev, pre, "linux-amd64", []releaseAsset{amd}, errReleaseAssets},
		{dev, pre, "linux-arm64", []releaseAsset{{arm.Name, "sha256:bad"}}, errReleaseAssets},
		{"devel", "", "linux-amd64", nil, errNoRelease},
	} {
		http.DefaultTransport = releaseTransport(func(req *http.Request) (*http.Response, error) {
			if tc.tag == "" || req.URL.String() != "https://api.github.com/repos/derDeno/runrs-runr/releases/tags/"+tc.tag {
				t.Fatalf("unexpected request %s", req.URL)
			}
			data, _ := json.Marshal(map[string]any{"tag_name": tc.tag, "target_commitish": revision, "assets": tc.assets})
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
		})
		got, err := resolveHostRelease(t.Context(), buildinfo.Info{Version: tc.version, Revision: revision}, tc.platform)
		if err != tc.want {
			t.Fatalf("%s %s: %v, want %v", tc.version, tc.platform, err, tc.want)
		}
		if err == nil && (got.tag != tc.tag || got.agent != tc.assets[0] || (got.runner.Name == runner) != (tc.platform == mac)) {
			t.Errorf("unexpected release %+v", got)
		}
		if err == nil {
			_, err = resolveHostRelease(t.Context(), buildinfo.Info{Version: tc.version, Revision: "wrong"}, tc.platform)
			if err != errNoRelease {
				t.Errorf("mismatched release revision: %v", err)
			}
		}
	}
}

func TestComponentVersionUsesDistribution(t *testing.T) {
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	const revision = "123456abcdef123456abcdef123456abcdef1234"
	for tag, channel := range map[string]string{"runrs-runr-2.0.0-dev-g123456abcdef": "dev", "v2.0.0": "stable"} {
		build := buildinfo.Info{Version: "1.2.3", ReleaseTag: tag, Revision: revision}
		if got := runnerChannel(build); got != channel {
			t.Fatalf("channel for %s = %s, want %s", tag, got, channel)
		}
		http.DefaultTransport = releaseTransport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/repos/derDeno/runrs-runr/releases/tags/"+tag {
				t.Fatalf("wrong distribution URL %s", req.URL)
			}
			asset := releaseAsset{host.AgentArchive(tag, "linux-amd64"), "sha256:" + strings.Repeat("a", 64)}
			body, _ := json.Marshal(map[string]any{"tag_name": tag, "target_commitish": revision, "assets": []releaseAsset{asset}})
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		})
		if got, err := resolveHostRelease(t.Context(), build, "linux-amd64"); err != nil || got.tag != tag {
			t.Fatalf("release for %s = %q, %v", tag, got.tag, err)
		}
	}
}

func TestMacInstaller(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	release := hostRelease{
		tag:    "v1.2.3",
		agent:  releaseAsset{"runrs-runr-agent-darwin-arm64-latest.tar.gz", digest},
		runner: releaseAsset{"actions-runner-osx-arm64-2.339.1.tar.gz", digest},
	}
	script := strings.Replace(macInstaller, "{{PREPARE}}", release.prepare(nil), 1)
	if strings.Contains(script, "xcodebuild") || strings.Contains(script, "xcrun") {
		t.Fatal("the privileged installer must not execute Xcode tools")
	}
	args := `set -- "$work/` + release.agent.Name + `" "$work/` + release.runner.Name + `" "$flutter"`
	if !strings.Contains(script, args) || !strings.Contains(script, "shasum -a 256 -c -") || strings.Count(script, "\ndownload '") != 2 {
		t.Fatal("expected verified agent and runner downloads followed by the Flutter SDK argument")
	}
	if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("invalid macOS installer: %v, %s", err, out)
	}
}

func TestMacInstallerChecksXcode(t *testing.T) {
	developer := filepath.Join(t.TempDir(), "Xcode.app", "Contents", "Developer")
	if err := os.MkdirAll(developer, 0755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		app, parent string
		ok          bool
	}{
		{"501 20 755", "0 80 775", true}, // admin-owned app in /Applications
		{"502 20 755", "0 80 775", false},
		{"501 20 775", "0 80 775", false},
		{"0 0 755", "501 20 755", false},
		{"0 20 775", "0 0 755", false},
		{"0 80 777", "0 0 755", false},
		{"0 0 755", "0 80 775", true},
	} {
		script := `set -eu
developer=$(cd -P "$1" && pwd -P)
owner="$2"
parent="$3"
id() {
  case "$2" in 501) echo '20 80 81' ;; 502) echo '20 81' ;; *) return 1 ;; esac
}
stat() {
  case "$3" in
    */Xcode.app|*/Xcode.app/*) echo "$owner" ;;
    *) echo "$parent" ;;
  esac
}
` + macCheckXcode
		out, err := exec.Command("sh", "-c", script, "check", developer, tc.app, tc.parent).CombinedOutput()
		if (err == nil) != tc.ok || (!tc.ok && len(out) == 0) {
			t.Errorf("Xcode %s, ancestor %s: %v, %s", tc.app, tc.parent, err, out)
		}
	}
}

func TestMacInstallerWaitsForAgent(t *testing.T) {
	const ready = `{"msg":"host key ready for approval","key_sha256":"new-key"}`
	for _, tc := range []struct {
		message, want string
		ok            bool
	}{
		{ready, "new-key", true},
		{`{"msg":"host agent failed","error":"macOS path must be controlled by root"}`, "controlled by root", false},
		{"", "Enrollment not confirmed", false},
	} {
		script := `set -eu
state="$1"
message="$2"
echo '{"msg":"host key ready for approval","key_sha256":"old-key"}' > "$state/launchd.out.log"
sleep() { :; }
launchctl() { echo "$message" >> "$state/launchd.out.log"; }
` + macStartAgent
		out, err := exec.Command("sh", "-c", script, "start", t.TempDir(), tc.message).CombinedOutput()
		if (err == nil) != tc.ok || !strings.Contains(string(out), tc.want) ||
			strings.Contains(string(out), "old-key") || strings.Contains(string(out), "check mark") != tc.ok {
			t.Errorf("agent message %q: %v, %s", tc.message, err, out)
		}
	}
}

func TestOneTimeInstaller(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl unavailable")
	}
	cert, key, err := host.CreateAuthority()
	if err != nil {
		t.Fatal(err)
	}
	ca, err := host.ManagedAuthority(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := host.OpenRegistry(t.Context(), filepath.Join(t.TempDir(), "hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	invitation, err := registry.Invite(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	m := &managedServer{config: managedConfig{CACert: cert}, registry: registry}
	m.active.Store(&managedRuntime{})
	server := httptest.NewUnstartedServer(m)
	agentTLS := ca.ServerTLS("127.0.0.1")
	server.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return agentTLS, nil
	}}
	server.StartTLS()
	defer server.Close()
	m.config.AgentOrigin = server.URL
	res := httptest.NewRecorder()
	m.issueInstaller(res, "test", "v1.0.0", pendingInstaller{script: "secret", invitation: invitation})
	var response struct{ InstallCommand string }
	if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil || strings.Contains(response.InstallCommand, "secret") {
		t.Fatalf("invalid response: %v", err)
	}
	// Capture the script in place of executing any privileged commands.
	run := func() ([]byte, error) {
		cmd := exec.Command("sh", "-c", "sudo() { cat \"$2\"; }\n"+response.InstallCommand)
		return cmd.CombinedOutput()
	}
	first, err := run()
	if err != nil || string(first) != "secret" {
		t.Fatalf("installer retrieval failed: %v, %s", err, first)
	}
	if _, err := run(); err == nil {
		t.Fatal("replayed download succeeded")
	}
	m.installers.Store("revoked", pendingInstaller{script: "secret", invitation: invitation})
	if err := registry.Revoke(t.Context(), "test"); err != nil {
		t.Fatal(err)
	}
	for _, auth := range []string{"", "Bearer invalid", "Bearer revoked"} {
		req := httptest.NewRequest("GET", "https://example.test/install.sh", nil)
		req.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		m.ServeHTTP(w, req)
		if w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected installer response: %d", w.Code)
		}
	}
}

func TestEnrolledLinuxProfileUpdate(t *testing.T) {
	cert, key, err := host.CreateAuthority()
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(cert)
	parsed, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "hosts.db")
	registry, err := host.OpenRegistry(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO hosts(name, deadline, serial, csr) VALUES ('lab', 0, '123', ?)`, parsed.RawSubjectPublicKeyInfo); err != nil {
		t.Fatal(err)
	}
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = releaseTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "ghcr.io" {
			t.Fatalf("profile update requested agent release: %s", req.URL)
		}
		body := `{"token":"test"}`
		if req.URL.Path != "/token" {
			body = fmt.Sprintf(`{"annotations":{%q:%q},"manifests":[{"digest":%q,"platform":{"os":"linux","architecture":"amd64"}}]}`,
				host.RunnerContractLabel, host.RunnerContract, "sha256:"+strings.Repeat("a", 64))
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	m := &managedServer{registry: registry, config: defaultConfig()}
	m.config.AgentOrigin, m.config.CACert = "https://controller.test", cert
	edit := httptest.NewRequest("POST", "/api/admin/configuration", nil)
	edit.PostForm = map[string][]string{
		"name": {"lab"}, "platform": {"linux-amd64"}, "profiles": {"general", "android"}, "host_parallel": {"3"},
		"slots_general": {"2"}, "slots_android": {"1"}, "raise_general": {"true"},
	}
	if err := updateHost(edit, &m.config); err != nil {
		t.Fatal(err)
	}
	_, pilot, err := m.config.runtimeSettings()
	if err != nil || pilot.RunnerSlots("lab", 4) != 3 || pilot.RunnerSlots("lab", 1) != 1 || pilot.ParallelPerHost != 1 ||
		pilot.ProfileSlots["lab"]["general"] != 2 || pilot.Profiles["general"].Parallel != 2 || pilot.ProfileSlots["lab"]["android"] != 1 {
		t.Fatalf("unexpected host capacity: %+v, %v", pilot, err)
	}
	issue := func() string {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/admin/configuration", nil)
		r.PostForm = map[string][]string{"name": {"lab"}, "revision": {"0"}}
		w := httptest.NewRecorder()
		if err := m.hostSetup(w, r, "installer"); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			ProfileUpdate  bool
			InstallCommand string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || !reply.ProfileUpdate {
			t.Fatalf("expected profile update: %v", err)
		}
		_, rest, _ := strings.Cut(reply.InstallCommand, "Authorization: Bearer ")
		token, _, _ := strings.Cut(rest, "'")
		return token
	}
	download := func(token string, want int) string {
		t.Helper()
		r := httptest.NewRequest("GET", "/install.sh", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		m.serveInstaller(w, r)
		if w.Code != want {
			t.Fatalf("download status %d, want %d", w.Code, want)
		}
		return w.Body.String()
	}
	token := issue()
	script := download(token, 200)
	download(token, 404)
	t.Run("universal", func(t *testing.T) {
		original := m.config.Hosts["lab"]
		defer func() { m.config.Hosts["lab"] = original }()
		edit.PostForm["profiles"] = []string{"linux", "linux-setup", "linux-docker"}
		if err := updateHost(edit, &m.config); err != nil {
			t.Fatal(err)
		}
		edit.PostForm.Set("revision", "0")
		if err := m.hostSetup(httptest.NewRecorder(), edit, "installer"); err == nil || !strings.Contains(err.Error(), "Update the Linux agent") {
			t.Fatalf("expected agent upgrade before installing new profiles: %v", err)
		}
		report := host.Poll{Version: host.Version, Resources: host.Resources{OS: "linux", Arch: "amd64", CPUs: 4},
			Inventory: &host.Inventory{UniversalLinux: true}}
		raw, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("UPDATE hosts SET report=?, last_seen=unixepoch() WHERE name='lab'", raw); err != nil {
			t.Fatal(err)
		}
		update := download(issue(), 200)
		if err := exec.Command("sh", "-n", "-c", update).Run(); err != nil {
			t.Fatal(err)
		}
		image := "ghcr.io/derdeno/runrs-runr-linux@sha256:" + strings.Repeat("a", 64)
		if strings.Count(update, "docker pull "+image) != 1 || strings.Count(update, "docker pull "+dind) != 1 ||
			strings.Count(update, `"image": "`+image+`"`) != 3 || strings.Count(update, `"docker_image":`) != 1 ||
			strings.Count(update, `"require_universal": true`) != 2 || strings.Count(update, `"sudo": true`) != 2 {
			t.Fatalf("expected three shared images and one daemon: %s", update)
		}
		if !strings.Contains(update, "-check-universal-linux") || !strings.Contains(update, "io.runrs-runr.runner.universal") ||
			strings.Index(update, "-check-universal-linux") > strings.Index(update, "docker pull") ||
			strings.Index(update, "docker image inspect") > strings.Index(update, `mv -f "$work/new"`) {
			t.Fatal("agent or image compatibility checks missing before the configuration change")
		}
		if strings.Contains(update, "playwright_cache") {
			t.Fatal("unexpected cache field in legacy bundle")
		}
		m.config.CachePreferred, m.config.CacheOrigin = true, "https://cache.test:8443"
		defer func() { m.config.CachePreferred, m.config.CacheOrigin = false, "" }()
		if err := m.hostSetup(httptest.NewRecorder(), edit, "installer"); err == nil || !strings.Contains(err.Error(), "cache capability") {
			t.Fatalf("expected cache capability check: %v", err)
		}
		report.Inventory.CacheSupported = true
		raw, err = json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec("UPDATE hosts SET report=?, last_seen=unixepoch() WHERE name='lab'", raw); err != nil {
			t.Fatal(err)
		}
		cached := download(issue(), 200)
		if strings.Count(cached, `"playwright_cache": "https://cache.test:8443"`) != 3 || !strings.Contains(cached, "-check-playwright-cache") {
			t.Fatal("missing cache profile or local capability probe")
		}
		if err := exec.Command("sh", "-n", "-c", cached).Run(); err != nil {
			t.Fatal(err)
		}
	})
	stale, revoked := issue(), issue()
	m.revision++
	download(stale, 404)
	m.revision--
	if err := registry.Revoke(t.Context(), "lab"); err != nil {
		t.Fatal(err)
	}
	download(revoked, 404)

	// Run the generated script against temporary paths and stub privileged commands.
	for _, mode := range []string{"success", "wrong-host", "legacy", "pull-failed", "restart-failed", "rollback-failed"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			local := cert
			if mode == "wrong-host" {
				local, _, err = host.CreateAuthority()
				if err != nil {
					t.Fatal(err)
				}
			}
			for name, data := range map[string][]byte{
				"host-ca.crt": cert, "host.crt": local, "host.key": key, "host-agent.json": []byte("old"),
			} {
				if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			const mocks = `id() { echo 0; }
uname() { if [ "$1" = -m ]; then echo x86_64; else echo Linux; fi; }
docker() { echo "$*"; [ "$1" != pull ] || [ "$mode" != pull-failed ]; }
install() { cp "$7" "$8"; }
sleep() { :; }
sudo() {
  [ "$*" = "-u runrs-runr -- /usr/local/bin/runrs-runr-agent -self-update=false -version" ] || return 1
  [ "$mode" != legacy ]
}
systemctl() {
  echo "$*"
  [ "$1" != is-active ] || case "$mode" in
    restart-failed) [ "$(cat "$config")" = old ];;
    rollback-failed) return 1;;
  esac
}
journalctl() {
  echo unrelated-log-entry
  echo '{"msg":"host agent failed","error":"invalid local profile"}'
}
mode=$1
`
			testScript := strings.NewReplacer("/etc/runrs-runr", ".", "/var/lib/runrs-runr", ".").Replace(script)
			cmd := exec.Command("sh", "-c", mocks+testScript, "update", mode)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if (err == nil) != (mode == "success") {
				t.Fatalf("update: %v, %s", err, out)
			}
			data, err := os.ReadFile(filepath.Join(dir, "host-agent.json"))
			if err != nil {
				t.Fatal(err)
			}
			if mode != "success" {
				log := string(out)
				if string(data) != "old" {
					t.Fatalf("failed update left changes: %s, %s", data, out)
				}
				switch mode {
				case "restart-failed", "rollback-failed":
					if strings.Count(log, "restart runrs-runr-agent.service") != 2 || !strings.Contains(log, "invalid local profile") || strings.Contains(log, "unrelated-log-entry") {
						t.Fatalf("missing restart diagnostics or rollback: %s", log)
					}
					if strings.Contains(log, "previous configuration is active") != (mode == "restart-failed") ||
						strings.Contains(log, "still failed to start") != (mode == "rollback-failed") {
						t.Fatalf("incorrect rollback status: %s", log)
					}
				default:
					if strings.Contains(log, "restart ") {
						t.Fatalf("unexpected restart: %s", log)
					}
					if mode == "legacy" && (strings.Contains(log, "pull ") || !strings.Contains(log, "Generate upgrade command")) {
						t.Fatalf("expected upgrade instructions before pulling images: %s", log)
					}
				}
				return
			}
			var cfg struct {
				Parallel int
				Profiles map[string]host.Profile
			}
			if err := json.Unmarshal(data, &cfg); err != nil {
				t.Fatal(err)
			}
			if cfg.Parallel != 3 || len(cfg.Profiles) != 2 || cfg.Profiles["general"].Parallel != 2 {
				t.Fatalf("expected three runner slots and two profiles on one agent: %+v", cfg)
			}
			general := cfg.Profiles["general"]
			android := cfg.Profiles["android"]
			if strings.Contains(string(data), `"execution"`) ||
				general.CacheKind != "general" || general.CacheVersion != "node24-py312-docker29" ||
				android.CacheKind != "android" || android.CacheVersion != "flutter3501-java21-api36-ndk28" {
				t.Fatalf("profile update changed the legacy agent format: %+v", cfg.Profiles)
			}
			if general.DockerImage != dind || general.DockerRAM != 0 || general.DockerMilliCPU != 0 ||
				strings.Contains(string(data), "trusted_docker") ||
				cfg.Profiles["android"].DockerImage != "" || !strings.Contains(string(out), "pull "+dind) {
				t.Fatalf("expected a private Docker daemon only for General: %+v", cfg)
			}
			for _, name := range []string{"general", "android"} {
				image := cfg.Profiles[name].Image
				if !strings.Contains(image, "-"+name+"@sha256:") || !strings.Contains(string(out), "pull "+image) {
					t.Errorf("missing image for %s: %s", name, out)
				}
			}
			if strings.Count(string(out), "restart runrs-runr-agent.service") != 1 {
				t.Errorf("expected a single agent restart: %s", out)
			}
		})
	}
}

func TestInstallerChecksDownloadBeforeExtraction(t *testing.T) {
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("sha256sum unavailable")
	}
	asset := releaseAsset{"agent.tar.gz", fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("verified")))}
	release := hostRelease{tag: "v1.0.0", agent: asset}
	files := []bundleFile{{"agent.json", "literal ' $(false)", 0600}}
	for _, data := range []string{"verified", "corrupted"} {
		script := `set -eu
work=$1
data=$2
curl() { printf '%s' "$data" > "$work/agent.tar.gz"; }
` + release.prepare(files) + `
[ "$(cat "$bundle_dir/agent.json")" = "literal ' \$(false)" ]
[ "$1" = "$work/agent.tar.gz" ]
echo ready`
		cmd := exec.Command("sh", "-c", script, "test", t.TempDir(), data)
		out, err := cmd.CombinedOutput()
		if (err == nil) != (data == "verified") || strings.Contains(string(out), "ready") != (data == "verified") {
			t.Fatalf("download %q: %v, %s", data, err, out)
		}
	}
}
