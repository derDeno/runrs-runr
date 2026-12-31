package main

import (
	"context"
	"crypto/sha256"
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
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/host"
)

func TestOneTimeAgentUpgrade(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hosts.db")
	registry, err := host.OpenRegistry(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	policy, err := control.Open(ctx, filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer policy.Close()
	m := &managedServer{registry: registry, policy: policy, config: defaultConfig()}
	m.config.CACert, _, err = host.CreateAuthority()
	if err != nil {
		t.Fatal(err)
	}
	m.config.AgentOrigin = "https://controller.test"
	busy := false
	m.active.Store(&managedRuntime{runtime: runtime{hostActive: func(_ context.Context, name string, _ int64) (bool, error) {
		if name != "lab" {
			t.Fatal("checked the wrong host")
		}
		return busy, nil
	}}})
	if _, err := db.Exec(`INSERT INTO hosts(name,deadline,serial,csr,last_seen,report)
		VALUES ('lab',0,'123',?,unixepoch(),?)`, []byte("host key"), `{"version":2,"resources":{"os":"linux","arch":"amd64"}}`); err != nil {
		t.Fatal(err)
	}
	drain := func(on bool) {
		t.Helper()
		if err := policy.Change(ctx, control.Audit{Actor: "admin", Action: "drain"}, func(s *control.Settings) error {
			s.DrainingHosts = map[string]bool{"lab": on}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	old, version, revision := http.DefaultTransport, buildinfo.Version, buildinfo.Revision
	t.Cleanup(func() { http.DefaultTransport, buildinfo.Version, buildinfo.Revision = old, version, revision })
	buildinfo.Version, buildinfo.Revision = "1.2.3", "abc"
	http.DefaultTransport = releaseTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/repos/derDeno/runrs-runr/releases/tags/v1.2.3" {
			t.Fatalf("unexpected lookup %s", req.URL)
		}
		body := `{"tag_name":"v1.2.3","target_commitish":"abc","assets":[{"name":"runrs-runr-agent-linux-amd64-latest.tar.gz","digest":"sha256:` + strings.Repeat("a", 64) + `"}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	issue := func(allowed bool) string {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/admin", nil)
		r.PostForm = map[string][]string{"target": {"lab"}}
		w := httptest.NewRecorder()
		if err := m.issueAgentUpgrade(w, r); (err == nil) != allowed {
			t.Fatalf("issue (allowed %v): %v", allowed, err)
		}
		if !allowed {
			return ""
		}
		var result struct {
			InstallCommand, HostName, Release string
			ProfileUpdate                     bool
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.HostName != "lab" || result.Release != "v1.2.3" || result.ProfileUpdate {
			t.Fatalf("bad upgrade response: %v", err)
		}
		_, rest, _ := strings.Cut(result.InstallCommand, "Authorization: Bearer ")
		token, _, _ := strings.Cut(rest, "'")
		return token
	}
	get := func(token string, want int) {
		t.Helper()
		r := httptest.NewRequest("GET", "/install.sh", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		m.serveInstaller(w, r)
		if w.Code != want || (want == 200 && !strings.Contains(w.Body.String(), "runrs-runr-agent-linux-amd64-latest.tar.gz")) {
			t.Fatalf("upgrade download status %d, want %d", w.Code, want)
		}
	}
	issue(false)
	drain(true)
	token := issue(true)
	get(token, 200)
	get(token, 404)
	token = issue(true)
	drain(false)
	get(token, 404)
	pause := func(on bool) {
		t.Helper()
		if err := policy.Change(ctx, control.Audit{Actor: "admin", Action: "scheduling"}, func(s *control.Settings) error {
			s.StartsPaused = on
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	pause(true)
	get(issue(true), 200)
	m.config.Hosts["lab"] = managedHost{Platform: "linux-amd64", Profiles: []string{"general", "android"}}
	view := httptest.NewRequest("GET", "/api/admin/configuration?section=hosts", nil)
	if got := m.view(view).AgentActions["lab"]; got != "upgrade" {
		t.Fatalf("expected upgrade command for enrolled Linux agent, got %q", got)
	}
	setup := httptest.NewRequest("POST", "/api/admin/configuration", nil)
	setup.PostForm = map[string][]string{"name": {"lab"}, "revision": {"0"}, "action": {"upgrade agent"}}
	response := httptest.NewRecorder()
	if err := m.change(response, setup); err != nil {
		t.Fatal(err)
	}
	var result struct {
		AgentUpgrade, ProfileUpdate bool
		InstallCommand              string
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || !result.AgentUpgrade || result.ProfileUpdate {
		t.Fatalf("expected a Linux agent-only upgrade, got %v", err)
	}
	_, rest, _ := strings.Cut(result.InstallCommand, "Authorization: Bearer ")
	setupToken, _, _ := strings.Cut(rest, "'")
	get(setupToken, 200)
	token = issue(true)
	pause(false)
	get(token, 404)
	pause(true)
	token = issue(true)
	busy = true
	issue(false)
	get(token, 404)
	busy = false
	token = issue(true)
	if _, err := db.Exec("UPDATE hosts SET last_seen=unixepoch()-7200"); err != nil {
		t.Fatal(err)
	}
	get(token, 404)
	issue(false)
	if _, err := db.Exec("UPDATE hosts SET last_seen=unixepoch()"); err != nil {
		t.Fatal(err)
	}
	token = issue(true)
	if _, err := db.Exec(`UPDATE hosts SET report='{"version":2,"resources":{"os":"linux","arch":"amd64"},"statuses":[{"phase":"running"}]}'`); err != nil {
		t.Fatal(err)
	}
	get(token, 404)
	issue(false)
	if _, err := db.Exec(`UPDATE hosts SET report='{"version":2,"resources":{"os":"linux","arch":"amd64"}}'`); err != nil {
		t.Fatal(err)
	}
	token = issue(true)
	m.revision++
	get(token, 404)
	token = issue(true)
	if _, err := db.Exec("UPDATE hosts SET generation=generation+1"); err != nil {
		t.Fatal(err)
	}
	get(token, 404)
	token = issue(true)
	if _, err := db.Exec(`UPDATE hosts SET report='{"version":2,"resources":{"os":"linux","arch":"amd64"},"inventory":{"update":{}}}'`); err != nil {
		t.Fatal(err)
	}
	get(token, 404)
	issue(false)
}

func TestHostSetupUpgradesEnrolledMac(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "hosts.db")
	registry, err := host.OpenRegistry(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	policy, err := control.Open(ctx, filepath.Join(dir, "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer policy.Close()
	m := &managedServer{registry: registry, policy: policy, config: defaultConfig()}
	m.config.AgentOrigin = "https://controller.test"
	m.config.Hosts["mac"] = managedHost{Platform: "darwin-arm64", Accounts: map[int64]string{1: "ci"}}
	if _, err := db.Exec(`INSERT INTO hosts(name,deadline,serial,csr,last_seen,report)
		VALUES ('mac',0,'123',?,unixepoch(),?)`, []byte("mac key"), `{"version":2,"resources":{"os":"darwin","arch":"arm64"}}`); err != nil {
		t.Fatal(err)
	}
	original, tag, revision := http.DefaultTransport, buildinfo.ReleaseTag, buildinfo.Revision
	t.Cleanup(func() { http.DefaultTransport, buildinfo.ReleaseTag, buildinfo.Revision = original, tag, revision })
	buildinfo.ReleaseTag, buildinfo.Revision = "v1.2.3", "abc"
	http.DefaultTransport = releaseTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/repos/derDeno/runrs-runr/releases/tags/v1.2.3" {
			t.Fatalf("unexpected lookup %s", req.URL)
		}
		digest := "sha256:" + strings.Repeat("a", 64)
		body := fmt.Sprintf(`{"tag_name":"v1.2.3","target_commitish":"abc","assets":[
			{"name":"runrs-runr-agent-darwin-arm64-latest.tar.gz","digest":%q},
			{"name":"actions-runner-osx-arm64-2.339.1.tar.gz","digest":%q}]}`, digest, digest)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	command := func(action string) (*httptest.ResponseRecorder, error) {
		r := httptest.NewRequest("POST", "/api/admin/configuration", nil)
		r.PostForm = map[string][]string{"name": {"mac"}, "revision": {"0"}, "action": {action}}
		w := httptest.NewRecorder()
		return w, m.change(w, r)
	}
	view := httptest.NewRequest("GET", "/api/admin/configuration?section=hosts", nil)
	if got := m.view(view).AgentActions["mac"]; got != "upgrade" {
		t.Fatalf("expected upgrade command for enrolled Mac, got %q", got)
	}
	if _, err := command("installer"); err == nil || !strings.Contains(err.Error(), "Scheduling") {
		t.Fatalf("expected scheduling instructions, got %v", err)
	}
	if err := policy.Change(ctx, control.Audit{Actor: "admin", Action: "pause"}, func(s *control.Settings) error {
		s.StartsPaused = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := command("bundle"); err == nil {
		t.Fatal("issued a new enrollment bundle for an enrolled Mac")
	}
	w, err := command("installer")
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		AgentUpgrade, ProfileUpdate       bool
		InstallCommand, HostName, Release string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || !result.AgentUpgrade || result.ProfileUpdate ||
		result.HostName != "mac" || result.Release != "v1.2.3" {
		t.Fatalf("expected a Mac upgrade command, got %v", err)
	}
	_, rest, _ := strings.Cut(result.InstallCommand, "Authorization: Bearer ")
	token, _, _ := strings.Cut(rest, "'")
	r := httptest.NewRequest("GET", "/install.sh", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	m.serveInstaller(w, r)
	script := w.Body.String()
	if w.Code != 200 || !strings.Contains(script, "launchctl bootout") || !strings.Contains(script, "-self-update") ||
		strings.Contains(script, "enrollment.code") || strings.Contains(script, "flutter") || strings.Contains(script, "actions-runner-osx") {
		t.Fatal("host setup did not return the macOS agent-only upgrade")
	}
	if _, err := db.Exec(`UPDATE hosts SET report='{"version":2,"resources":{"os":"darwin","arch":"arm64"},"inventory":{"update":{}}}'`); err != nil {
		t.Fatal(err)
	}
	if got := m.view(view).AgentActions["mac"]; got != "update" {
		t.Fatalf("expected remote updates for upgraded Mac, got %q", got)
	}
	if _, err := command("installer"); err == nil || !strings.Contains(err.Error(), "Update agent") {
		t.Fatalf("expected remote update instructions, got %v", err)
	}
	m.config.Hosts["fresh"] = m.config.Hosts["mac"]
	r = httptest.NewRequest("POST", "/api/admin/configuration", nil)
	r.PostForm = map[string][]string{"name": {"fresh"}, "revision": {"0"}, "action": {"installer"}}
	w = httptest.NewRecorder()
	if err := m.change(w, r); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.AgentUpgrade || result.HostName != "fresh" {
		t.Fatalf("new Mac did not get a fresh install command: %v", err)
	}
}

func TestAgentUpgradeScript(t *testing.T) {
	cert, key, err := host.CreateAuthority()
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(cert)
	parsed, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(parsed.RawSubjectPublicKeyInfo))
	const binary = "#!/bin/sh\n[ \"$*\" = '-self-update -version' ]\n"
	archive, err := packBundle([]bundleFile{{"runrs-runr-agent", binary, 0755}})
	if err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"linux-amd64", "linux-arm64", "darwin-arm64"} {
		release := hostRelease{tag: "v1.2.3", agent: releaseAsset{host.AgentArchive("v1.2.3", platform), fmt.Sprintf("sha256:%x", sha256.Sum256(archive))}}
		script := release.upgradeScript(platform, fingerprint, string(cert))
		if strings.Contains(script, "{{") || strings.Contains(script, "enrollment.code") || strings.Contains(script, "flutter") || strings.Contains(script, "docker pull") {
			t.Fatal("unexpected installation steps")
		}
		for _, mode := range []string{"success", "wrong-key", "wrong-ca", "bad-download", "restart-failed"} {
			t.Run(platform+"/"+mode, func(t *testing.T) {
				dir := t.TempDir()
				unit := strings.Replace(linuxService, " -self-update", "", 1)
				if platform == "darwin-arm64" {
					unit = strings.Replace(macService, "<string>-self-update</string>", "", 1)
				}
				local := strings.NewReplacer(
					"/usr/local/bin/runrs-runr-agent", "./agent", "/opt/runrs-runr/agent", "./agent",
					"/etc/systemd/system/runrs-runr-agent.service", "./unit", "/Library/LaunchDaemons/com.runrs-runr.agent.plist", "./unit",
					"/private/var/lib/runrs-runr-macos/state", "./state", "/var/lib/runrs-runr", "./state",
					"/etc/runrs-runr/host-agent.json", "./config", "/private/etc/runrs-runr/agent.json", "./config",
				)
				if err := os.Mkdir(filepath.Join(dir, "state"), 0700); err != nil {
					t.Fatal(err)
				}
				files := map[string][]byte{"unit": []byte(local.Replace(unit)), "agent": []byte("previous"), "config": []byte("keep"),
					"host-ca.crt": cert, "state/host.crt": cert, "state/host.key": key, "archive": archive}
				if mode == "wrong-key" {
					_, files["state/host.key"], err = host.CreateAuthority()
					if err != nil {
						t.Fatal(err)
					}
				}
				if mode == "wrong-ca" {
					files["host-ca.crt"] = []byte("different")
				}
				for name, data := range files {
					if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
						t.Fatal(err)
					}
				}
				const mocks = `mode=$1
platform=$2
id() { echo 0; }
uname() {
  case "$platform:$1" in
    darwin-arm64:-s) echo Darwin;; darwin-arm64:-m) echo arm64;;
    linux-amd64:-m) echo x86_64;; linux-arm64:-m) echo aarch64;; *) echo Linux;;
  esac
}
curl() { if [ "$mode" = bad-download ]; then echo bad > "$7"; else cp archive "$7"; fi; }
install() { command install -m 0755 "$7" "$8"; }
sleep() { :; }
plutil() { :; }
running() { [ "$mode" != restart-failed ] || ! grep -q self-update unit; }
systemctl() {
  case "$1:${3:-}" in
    show:FragmentPath) echo ./unit;; show:User) echo runrs-runr;;
    stop:*) echo stop >> calls;; start:*) echo start >> calls;; is-active:*) running;;
  esac
}
launchctl() {
  case "$1" in
    bootout) echo stop >> calls;; bootstrap) echo start >> calls;;
    print) running && echo 'state = running';;
  esac
}
`
				cmd := exec.Command("sh", "-c", mocks+local.Replace(script), "upgrade", mode, platform)
				cmd.Dir = dir
				out, err := cmd.CombinedOutput()
				if (err == nil) != (mode == "success") {
					t.Fatalf("%v: %s", err, out)
				}
				if mode == "success" {
					files["agent"] = []byte(binary)
					wantUnit := linuxService
					if platform == "darwin-arm64" {
						wantUnit = macService
					}
					files["unit"] = []byte(local.Replace(wantUnit))
				}
				for name, want := range files {
					got, err := os.ReadFile(filepath.Join(dir, name))
					if err != nil || string(got) != string(want) {
						t.Fatalf("unexpected %s after upgrade: %v, %s", name, err, out)
					}
				}
				calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
				want := map[string]string{"success": "stop\nstart\n", "restart-failed": "stop\nstart\nstop\nstart\n"}[mode]
				if string(calls) != want {
					t.Fatalf("unexpected service changes: %q, %s", calls, out)
				}
			})
		}
	}
}
