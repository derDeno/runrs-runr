package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/host"
)

// The admin action, host setup and /install.sh all hold m.mu.RLock.
// Recheck the live host and scheduler at redemption, independently of other hosts.
func (m *managedServer) upgradeTarget(ctx context.Context, name string) (host.HostRecord, string, error) {
	var empty host.HostRecord
	policy, err := m.policy.Read(ctx)
	if err != nil {
		return empty, "", err
	}
	items, err := m.registry.List(ctx)
	if err != nil {
		return empty, "", err
	}
	for _, item := range items {
		if item.Name != name {
			continue
		}
		if item.Enrollment == "enrolled" && item.Poll != nil && item.Poll.UpdatePlatform() != "" {
			return empty, "", errors.New("Remote updates are enabled. Use Update agent under Operations → Hosts.")
		}
		platform := item.UpgradePlatform(time.Now(), policy.HostTimeout())
		if m.config.AgentOrigin == "" || platform == "" {
			break
		}
		if !policy.DrainingHosts[name] {
			return empty, "", errors.New("Drain the host under Operations → Hosts before generating the upgrade command.")
		}
		if !item.Poll.Idle() {
			return empty, "", errors.New("host has an unfinished local assignment")
		}
		if active := m.active.Load(); active != nil && active.hostActive != nil {
			busy, err := active.hostActive(ctx, name, 0)
			if err != nil {
				return empty, "", err
			}
			if busy {
				return empty, "", errors.New("wait for the host's reservation to clear")
			}
		}
		return item, platform, nil
	}
	return empty, "", errors.New("upgrade commands require a drained, online host without remote agent updates")
}

func (m *managedServer) issueAgentUpgrade(w http.ResponseWriter, r *http.Request) error {
	return m.generateAgentUpgrade(w, r, r.PostForm.Get("target"), "")
}

func (m *managedServer) generateAgentUpgrade(w http.ResponseWriter, r *http.Request, name, expectedPlatform string) error {
	item, platform, err := m.upgradeTarget(r.Context(), name)
	if err != nil {
		return err
	}
	if expectedPlatform != "" && platform != expectedPlatform {
		return errors.New("The saved platform does not match the enrolled host.")
	}
	release, err := resolveHostRelease(r.Context(), buildinfo.Current(), platform)
	if err != nil {
		return err
	}
	if err := m.policy.Record(r.Context(), control.Audit{
		Actor: "admin", Action: "upgrade agent", Target: item.Name, Detail: release.tag,
	}); err != nil {
		return err
	}
	m.issueInstaller(w, item.Name, release.tag, pendingInstaller{
		updateHost: item.Name, generation: item.Generation, revision: m.revision, upgradePlatform: platform,
		script: release.upgradeScript(platform, item.Fingerprint, string(m.config.CACert)),
	})
	return nil
}

func (r hostRelease) upgradeScript(platform, fingerprint, ca string) string {
	setup, check := upgradeLinux, "sha256sum"
	if platform == "darwin-arm64" {
		setup, check = upgradeMac, "shasum -a 256"
	}
	return strings.NewReplacer(
		"{{SETUP}}", setup, "{{PLATFORM}}", platform, "{{CA}}", shellQuote(ca),
		"{{KEY}}", fingerprint, "{{CHECK}}", check, "{{ARCHIVE}}", r.agent.Name,
		"{{DOWNLOAD}}", r.download(check, r.agent),
	).Replace(upgradeAgent)
}

const upgradeLinux = `binary=/usr/local/bin/runrs-runr-agent
unit=/etc/systemd/system/runrs-runr-agent.service
config=/etc/runrs-runr/host-agent.json
state=/var/lib/runrs-runr
group=root
service=runrs-runr-agent.service
prepare_service() {
  sed 's|^ExecStart=/usr/local/bin/runrs-runr-agent |&-self-update |' "$unit" > "$units/new"
  grep -Fq 'ExecStart=/usr/local/bin/runrs-runr-agent -self-update ' "$units/new"
}
stop_service() { systemctl stop "$service"; }
start_service() {
  systemctl daemon-reload && systemctl start "$service" &&
    sleep 3 && systemctl is-active --quiet "$service"
}
systemctl is-active --quiet "$service"
[ "$(systemctl show -p FragmentPath --value "$service")" = "$unit" ]
[ "$(systemctl show -p User --value "$service")" = runrs-runr ]
`

const upgradeMac = `binary=/opt/runrs-runr/agent
unit=/Library/LaunchDaemons/com.runrs-runr.agent.plist
config=/private/etc/runrs-runr/agent.json
state=/private/var/lib/runrs-runr-macos/state
group=wheel
service=system/com.runrs-runr.agent
prepare_service() {
  sed 's|<string>/opt/runrs-runr/agent</string>|&<string>-self-update</string>|' "$unit" > "$units/new"
  grep -Fq '<string>/opt/runrs-runr/agent</string><string>-self-update</string>' "$units/new" &&
    plutil -lint "$units/new"
}
stop_service() { launchctl bootout "$service"; }
start_service() {
  launchctl bootstrap system "$unit" && sleep 3 &&
    launchctl print "$service" | grep -q 'state = running'
}
launchctl print "$service" >/dev/null
`

const upgradeAgent = `#!/bin/sh
set -eu
[ "$(id -u)" -eq 0 ] || { echo "Run with sudo." >&2; exit 1; }
case "$(uname -s):$(uname -m):{{PLATFORM}}" in
  Linux:x86_64:linux-amd64|Linux:aarch64:linux-arm64|Darwin:arm64:darwin-arm64) ;;
  *) echo "Wrong host platform." >&2; exit 1;;
esac
{{SETUP}}
[ -f "$config" ] && [ -f "$unit" ] && [ ! -L "$unit" ] && [ -f "$binary" ] && [ ! -L "$binary" ] &&
  [ -s "$state/host.crt" ] && [ -s "$state/host.key" ] &&
  [ ! -e "$state/agent-current" ] && [ ! -e "$state/agent-pending" ] || {
    echo "Expected an enrolled agent with the original service paths." >&2; exit 1;
  }
if grep -q -- '-self-update' "$unit" || ! grep -Fq "$config" "$unit" || ! grep -Fq "$state" "$unit"; then
  echo "Service already upgraded or using custom paths." >&2; exit 1
fi
umask 077
work=$(mktemp -d "$(dirname "$binary")/.upgrade.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
printf '%s' {{CA}} | cmp -s - "$(dirname "$config")/host-ca.crt" || { echo "Wrong controller CA." >&2; exit 1; }
openssl x509 -in "$state/host.crt" -noout -pubkey > "$work/pub.pem"
openssl pkey -pubin -in "$work/pub.pem" -outform DER -out "$work/pub.der"
echo "{{KEY}}  $work/pub.der" | {{CHECK}} -c - || { echo "Wrong enrolled host." >&2; exit 1; }
openssl pkey -in "$state/host.key" -pubout -outform DER -out "$work/key.der"
cmp -s "$work/key.der" "$work/pub.der" || { echo "Host key mismatch." >&2; exit 1; }
{{DOWNLOAD}}
tar -xzf "$work/{{ARCHIVE}}" -C "$work" runrs-runr-agent
install -o root -g "$group" -m 0755 "$work/runrs-runr-agent" "$work/new"
"$work/new" -self-update -version
units=$(mktemp -d "$(dirname "$unit")/.upgrade.XXXXXXXX")
rollback=no
cleanup() {
  if [ "$rollback" = yes ]; then
    echo "Upgrade failed. Restoring the previous agent and service." >&2
    stop_service || true
    mv -f "$work/previous" "$binary"
    mv -f "$units/previous" "$unit"
    start_service || echo "Check the restored service." >&2
  fi
  rm -rf "$work" "$units"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
cp -p "$binary" "$work/previous"
cp -p "$unit" "$units/previous"
cp -p "$unit" "$units/new"
prepare_service
stop_service
rollback=yes
mv -f "$work/new" "$binary"
mv -f "$units/new" "$unit"
start_service || exit 1
rollback=no
echo "Agent upgraded. Check Operations > Hosts for Update agent before accepting new jobs."
`
