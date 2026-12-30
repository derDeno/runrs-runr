package main

import (
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/webui"
)

type pendingInstaller struct {
	script, invitation string
	updateHost         string
	upgradePlatform    string
	generation         int64
	revision           int
}

// Called with m.mu held for reading.
func (m *managedServer) issueInstaller(w http.ResponseWriter, name, tag string, installer pendingInstaller) {
	token := rand.Text()
	m.installers.Store(token, installer)
	time.AfterFunc(host.InvitationLifetime, func() { m.installers.Delete(token) })

	// Trust only the managed host CA for the first download. Keep the token
	// out of URLs and curl's command line and finish the transfer before sudo.
	command := fmt.Sprintf(`(
  set -eu
  umask 077
  dir=$(mktemp -d)
  trap 'rm -rf "$dir"' EXIT
  printf '%%s' %s > "$dir/ca.crt"
  printf '%%s\n' 'Authorization: Bearer %s' | curl -qfsS --cacert "$dir/ca.crt" -H @- -o "$dir/install.sh" %s
  sudo sh "$dir/install.sh"
)`, shellQuote(string(m.config.CACert)), token, shellQuote(m.config.AgentOrigin+"/install.sh"))
	webui.JSON(w, http.StatusOK, map[string]any{
		"InstallCommand": command, "HostName": name, "Release": tag,
		"ProfileUpdate": installer.updateHost != "" && installer.upgradePlatform == "",
		"AgentUpgrade":  installer.upgradePlatform != "",
	})
}

func (m *managedServer) installerValid(r *http.Request, installer pendingInstaller) bool {
	if installer.updateHost == "" {
		return m.registry.InvitationActive(r.Context(), installer.invitation)
	}
	if installer.upgradePlatform != "" {
		item, platform, err := m.upgradeTarget(r.Context(), installer.updateHost)
		return err == nil && installer.revision == m.revision && installer.generation == item.Generation &&
			platform == installer.upgradePlatform
	}
	_, generation, err := m.registry.EnrolledKey(r.Context(), installer.updateHost)
	return err == nil && generation > 0 && generation == installer.generation &&
		m.revision == installer.revision && m.mayConfigure(r.Context()) == nil
}

func (m *managedServer) serveInstaller(w http.ResponseWriter, r *http.Request) {
	webui.Headers(w)
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	value, _ := m.installers.LoadAndDelete(token)
	installer, ok := value.(pendingInstaller)
	if !ok || !m.installerValid(r, installer) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="install.sh"`)
	io.WriteString(w, installer.script)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func (r hostRelease) prepare(files []bundleFile) string {
	var script strings.Builder
	script.WriteString("bundle_dir=$work\n")
	for _, file := range files {
		fmt.Fprintf(&script, "printf '%%s' %s > \"$work/%s\"\n", shellQuote(file.content), file.name)
	}
	check := "sha256sum"
	if r.runner.Name != "" {
		check = "shasum -a 256"
		script.WriteString(`printf 'Absolute path to the prepared Apple silicon Flutter SDK: '
IFS= read -r flutter </dev/tty
case "$flutter" in /*) ;; *) echo "An absolute path is required."; exit 1;; esac
[ -x "$flutter/bin/flutter" ] || { echo "Flutter SDK not found."; exit 1; }
`)
	}
	script.WriteString(r.download(check, r.agent, r.runner))
	fmt.Fprintf(&script, `set -- "$work/%s"`, r.agent.Name)
	if r.runner.Name != "" {
		fmt.Fprintf(&script, ` "$work/%s" "$flutter"`, r.runner.Name)
	}
	return script.String()
}

func (r hostRelease) download(check string, assets ...releaseAsset) string {
	var script strings.Builder
	fmt.Fprintf(&script, `download() {
  echo "Downloading $1 from %s"
  curl -qfsSL --proto '=https' --retry 2 -o "$work/$1" "https://github.com/derDeno/runrs-runr/releases/download/%s/$1"
  (cd "$work" && printf '%%s  %%s\n' "$2" "$1" | %s -c -)
}
`, r.tag, r.tag, check)
	for _, asset := range assets {
		if asset.Name != "" {
			fmt.Fprintf(&script, "download %s %s\n", shellQuote(asset.Name), shellQuote(strings.TrimPrefix(asset.Digest, "sha256:")))
		}
	}
	return script.String()
}
