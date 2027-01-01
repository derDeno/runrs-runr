package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
	"github.com/derDeno/runrs-runr/internal/host"
)

const dind = host.DefaultDockerImage

// Only the two new profiles need the extended agent configuration.
type linuxProfileSpec struct {
	image     string
	amd64Only bool
	local     host.Profile
}

var linuxProfiles = map[string]linuxProfileSpec{
	"linux":        {image: "linux"},
	"linux-setup":  universalProfile(false),
	"linux-docker": universalProfile(true),
	"general": {
		image: "general",
		local: host.Profile{CacheKind: "general", CacheVersion: "node24-py312-docker29"},
	},
	"android": {
		image: "android", amd64Only: true,
		local: host.Profile{CacheKind: "android", CacheVersion: "flutter3501-java21-api36-ndk28"},
	},
}

func universalProfile(docker bool) linuxProfileSpec {
	return linuxProfileSpec{image: "linux", local: host.Profile{
		RequireUniversal: true, CacheVersion: "linux-v1",
		Execution: &host.LinuxExecution{Sudo: true, Docker: docker, Caches: host.PackageCaches{NPM: true, Pip: true}},
	}}
}

func (s linuxProfileSpec) supports(platform string) bool {
	return platform == "linux-amd64" || (platform == "linux-arm64" && !s.amd64Only)
}

func (m *managedServer) hostSetup(w http.ResponseWriter, r *http.Request, action string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	name := value(r, "name")
	if revision(r) != m.revision {
		return errors.New("configuration changed; reload this page")
	}
	entry, exists := m.config.Hosts[name]
	if !exists || m.config.AgentOrigin == "" {
		return errors.New("save the host and agent address before downloading a bundle")
	}
	if action == "upgrade agent" {
		return m.generateAgentUpgrade(w, r, name, entry.Platform)
	}
	automatic := action == "installer"
	cfg := m.config
	config := map[string]any{
		"controller": cfg.AgentOrigin, "ca_file": "host-ca.crt", "enrollment_file": "enrollment.code",
	}
	script := linuxInstaller
	var fingerprint string
	var generation int64
	files := []bundleFile{}
	if entry.Platform == "darwin-arm64" {
		key, _, err := m.registry.EnrolledKey(r.Context(), name)
		if err != nil {
			return err
		}
		if key != "" {
			if !automatic {
				return errors.New("This Mac is enrolled. Manage its agent under Operations → Hosts.")
			}
			return m.generateAgentUpgrade(w, r, name, entry.Platform)
		}
		if len(entry.Accounts) == 0 {
			return errors.New("connect a GitHub organization and enter its macOS CI account")
		}
		p := cfg.Profiles["macos"]
		config["installations"], config["profile"] = entry.Accounts, host.Profile{
			CPUs: p.CPUs, MemoryBytes: p.MemoryBytes, MinFreeBytes: p.MinFreeBytes, CacheVersion: "xcode-flutter",
		}
		config["work_root"] = "/private/var/lib/runrs-runr-macos/work"
		config["runner_template"] = "/opt/runrs-runr/runner"
		config["flutter_template"] = "/opt/runrs-runr/flutter"
		config["developer_dir"] = "/Applications/Xcode.app/Contents/Developer"
		script = macInstaller
		files = append(files, bundleFile{"com.runrs-runr.agent.plist", macService, 0644})
	} else {
		if automatic {
			var err error
			fingerprint, generation, err = m.registry.EnrolledKey(r.Context(), name)
			if err != nil {
				return err
			}
			if fingerprint != "" {
				if err := m.mayConfigure(r.Context()); err != nil {
					return err
				}
				script = linuxProfileUpdate
			}
		}
		config["docker_socket"], config["parallel"] = "/var/run/docker.sock", entry.runnerSlots(cfg.Parallel)
		profiles := make(map[string]host.Profile)
		images := make(map[string]string)
		var pulls []string
		var needsStorage, needsDocker, universal bool
		for _, profile := range entry.Profiles {
			universal = universal || linuxProfiles[profile].local.RequireUniversal
		}
		cacheOrigin := cfg.cacheFor(name)
		if (universal || cacheOrigin != "") && fingerprint != "" {
			policy, err := m.policy.Read(r.Context())
			if err != nil {
				return err
			}
			records, err := m.registry.List(r.Context())
			if err != nil {
				return err
			}
			ready := false
			for _, record := range records {
				if record.Name == name && record.Generation == generation && record.ReportFresh(time.Now(), policy.HostTimeout()) {
					ready = record.Poll.AgentPlatform() == entry.Platform && record.Poll.Inventory != nil && (!universal || record.Poll.Inventory.UniversalLinux) && (cacheOrigin == "" || record.Poll.Inventory.CacheSupported)
					break
				}
			}
			if !ready && cacheOrigin != "" {
				return errors.New("Update the Linux agent and wait for a fresh cache capability report.")
			}
			if !ready {
				return errors.New("Update the Linux agent in Hosts and wait for a fresh report before applying universal profiles.")
			}
		}
		for _, name := range entry.Profiles {
			spec, ok := linuxProfiles[name]
			if !ok || !spec.supports(entry.Platform) {
				return errors.New("unsupported Linux runner profile or platform")
			}
			p := cfg.Profiles[name]
			image, resolved := images[spec.image]
			if !resolved {
				var err error
				image, err = compatibleRunnerImage(r.Context(), spec.image, strings.TrimPrefix(entry.Platform, "linux-"))
				if err != nil {
					return err
				}
				images[spec.image] = image
				pulls = append(pulls, "docker pull "+image)
			}
			local := spec.local
			local.PlaywrightCache = cacheOrigin
			local.Image, local.RunnerContract = image, host.RunnerContract
			local.CPUs, local.MemoryBytes, local.MinFreeBytes = p.CPUs, p.MemoryBytes, p.MinFreeBytes
			if slots := entry.profileSlots(name, cfg.Parallel); slots > 1 {
				local.Parallel = slots
			}
			needsStorage = needsStorage || local.NeedsStorage()
			if local.Linux().Docker {
				needsDocker = true
				local.DockerImage = dind
				if p.MemoryBytes < host.MinDockerMemory {
					return errors.New("Docker profiles need at least 256 MiB for runner and daemon combined")
				}
			}
			profiles[name] = local
		}
		if universal {
			pulls = append(pulls, strings.Replace(linuxImageCheck, "{{IMAGE}}", images["linux"], 1))
		}
		if needsStorage {
			config["cache_helper_image"] = dind
			pulls = append(pulls, "docker pull "+dind)
		}
		config["profiles"] = profiles
		check := ""
		if universal {
			check = linuxUniversalCheck
			if fingerprint == "" {
				check = `"$work/runrs-runr-agent" -check-universal-linux`
			}
		} else if fingerprint != "" && needsDocker {
			check = linuxGeneralCheck
		}
		if cacheOrigin != "" {
			probe := strings.Replace(linuxUniversalCheck, "-check-universal-linux", "-check-playwright-cache", 1)
			if fingerprint == "" {
				probe = `"$work/runrs-runr-agent" -check-playwright-cache`
			}
			check += "\n" + probe
		}
		script = strings.Replace(script, "{{CHECK_AGENT}}", check, 1)
		script = strings.ReplaceAll(script, "{{ARCH}}", strings.TrimPrefix(entry.Platform, "linux-"))
		script = strings.Replace(script, "{{PULLS}}", strings.Join(pulls, "\n"), 1)
		files = append(files, bundleFile{"runrs-runr-agent.service", linuxService, 0644})
	}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	if fingerprint != "" {
		script = strings.NewReplacer(
			"{{KEY}}", fingerprint, "{{CA}}", shellQuote(string(cfg.CACert)),
			"{{CONFIG}}", shellQuote(string(data)+"\n"),
		).Replace(script)
		m.issueInstaller(w, name, "", pendingInstaller{
			script: script, updateHost: name, generation: generation, revision: m.revision,
		})
		return nil
	}
	var release hostRelease
	if automatic {
		release, err = resolveHostRelease(r.Context(), buildinfo.Current(), entry.Platform)
		if err != nil {
			return err
		}
	}
	invitation, err := m.registry.Invite(r.Context(), name)
	if err != nil {
		return err
	}
	files = append(files, bundleFile{"agent.json", string(data) + "\n", 0600},
		bundleFile{"host-ca.crt", string(cfg.CACert), 0644},
		bundleFile{"enrollment.code", invitation + "\n", 0600})
	if automatic {
		script = strings.Replace(script, "{{PREPARE}}", release.prepare(files), 1)
		m.issueInstaller(w, name, release.tag, pendingInstaller{script: script, invitation: invitation})
		return nil
	}
	script = strings.Replace(script, "{{PREPARE}}", `bundle_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)`, 1)
	files = append(files, bundleFile{"install.sh", script, 0700})
	bundle, err := packBundle(files)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name+"-runrs-runr.tar.gz"))
	_, err = w.Write(bundle)
	return err
}

type bundleFile struct {
	name, content string
	mode          int64
}

func packBundle(files []bundleFile) ([]byte, error) {
	var buffer bytes.Buffer
	zip := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(zip)
	for _, file := range files {
		err := archive.WriteHeader(&tar.Header{Name: file.name, Mode: file.mode, Size: int64(len(file.content))})
		if err != nil {
			return nil, err
		}
		if _, err := archive.Write([]byte(file.content)); err != nil {
			return nil, err
		}
	}
	err := errors.Join(archive.Close(), zip.Close())
	return buffer.Bytes(), err
}

const linuxPrerequisites = `#!/bin/sh
set -eu
[ "$(id -u)" -eq 0 ] || { echo "Run with sudo."; exit 1; }
case "$(uname -s):$(uname -m):{{ARCH}}" in Linux:x86_64:amd64|Linux:aarch64:arm64) ;; *) echo "Wrong host platform."; exit 1;; esac
command -v systemctl >/dev/null
docker version >/dev/null
`

// Self-updates can leave the original launcher on disk. Probe the running
// service's executable as the agent account, never as the installer user.
const linuxUniversalCheck = `pid=$(systemctl show -p MainPID --value "$service")
if ! sudo -u runrs-runr -- "/proc/$pid/exe" -check-universal-linux >/dev/null 2>&1; then
  echo "Update the Linux agent first and wait for a fresh report." >&2
  exit 1
fi`

const linuxImageCheck = `[ "$(docker image inspect --format '{{index .Config.Labels "io.runrs-runr.runner.universal"}}' {{IMAGE}})" = 1 ] || {
  echo "This Linux image does not support universal profiles. Update the image before continuing." >&2
  exit 1
}`

// The shared General Docker budget and -self-update shipped together.
// Probe the binary without starting an agent or requiring remote updates to be enabled.
const linuxGeneralCheck = `if ! sudo -u runrs-runr -- /usr/local/bin/runrs-runr-agent -self-update=false -version >/dev/null 2>&1; then
  echo "Could not verify agent support for the General profile's shared Docker budget." >&2
  echo "In Operations > Hosts, use Generate upgrade command or Update agent first. Then generate a new profile command." >&2
  exit 1
fi`

const linuxProfileUpdate = linuxPrerequisites + `config=/etc/runrs-runr/host-agent.json
state=/var/lib/runrs-runr
service=runrs-runr-agent.service
[ -f "$config" ] && [ -s "$state/host.crt" ] && [ -s "$state/host.key" ] || {
  echo "An enrolled runrs-runr agent is required." >&2; exit 1;
}
umask 077
work=$(mktemp -d /etc/runrs-runr/.update.XXXXXXXX)
trap 'rm -rf "$work"' EXIT
printf '%s' {{CA}} | cmp -s - /etc/runrs-runr/host-ca.crt || { echo "Wrong controller CA." >&2; exit 1; }
openssl x509 -in "$state/host.crt" -noout -pubkey > "$work/pub.pem"
openssl pkey -pubin -in "$work/pub.pem" -outform DER -out "$work/pub.der"
echo "{{KEY}}  $work/pub.der" | sha256sum -c - || { echo "Wrong enrolled host." >&2; exit 1; }
{{CHECK_AGENT}}
{{PULLS}}
printf '%s' {{CONFIG}} > "$work/agent.json"
install -o root -g runrs-runr -m 0640 "$work/agent.json" "$work/new"
cp -p "$config" "$work/previous"
restart_agent() {
  systemctl restart "$service" && sleep 2 && systemctl is-active --quiet "$service"
}
since=$(date +%s)
mv -f "$work/previous" "$config.bak"
mv -f "$work/new" "$config"
if ! restart_agent; then
  echo "Agent restart failed. Restoring the previous configuration." >&2
  mv -f "$config.bak" "$config"
  if restart_agent; then
    echo "The previous configuration is active. The new profiles were not applied." >&2
  else
    echo "Restored the previous configuration, but the agent still failed to start. Keep scheduling paused." >&2
  fi
  journalctl -u "$service" --since "@$since" -n 40 --no-pager -o cat 2>/dev/null |
    grep -F '"msg":"host agent failed"' >&2 || true
  echo "Check the service log with: sudo journalctl -u $service --since @$since --no-pager" >&2
  exit 1
fi
echo "Agent restarted. Check the reported profiles under Operations > Hosts before resuming job starts."
`

const linuxInstaller = linuxPrerequisites + `
[ ! -e /etc/runrs-runr/host-agent.json ] || { echo "A host agent is already configured."; exit 1; }
umask 077
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
{{PREPARE}}
tar -xzf "${1:?Pass the Linux agent archive from the corresponding GitHub release.}" -C "$work" runrs-runr-agent
{{CHECK_AGENT}}
{{PULLS}}
getent group runrs-runr >/dev/null || groupadd --gid 10001 runrs-runr
id runrs-runr >/dev/null 2>&1 || useradd --uid 10001 --gid runrs-runr --system --no-create-home --shell /usr/sbin/nologin runrs-runr
[ "$(id -u runrs-runr):$(id -g runrs-runr)" = "10001:10001" ] || { echo "The service account needs UID and GID 10001."; exit 1; }
install -m 0755 "$work/runrs-runr-agent" /usr/local/bin/runrs-runr-agent
install -d -o root -g runrs-runr -m 0750 /etc/runrs-runr
install -o root -g runrs-runr -m 0640 "$bundle_dir/agent.json" /etc/runrs-runr/host-agent.json
install -o root -g runrs-runr -m 0640 "$bundle_dir/host-ca.crt" "$bundle_dir/enrollment.code" /etc/runrs-runr/
install -m 0644 "$bundle_dir/runrs-runr-agent.service" /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now runrs-runr-agent.service
echo "In Operations > Hosts, click the check mark and compare the fingerprint with key_sha256 in journalctl -u runrs-runr-agent before approving."
`

const linuxService = `[Unit]
Description=runrs-runr Linux host agent
After=network-online.target docker.service
Wants=network-online.target docker.service

[Service]
User=runrs-runr
SupplementaryGroups=docker
StateDirectory=runrs-runr
StateDirectoryMode=0700
UMask=0077
ExecStart=/usr/local/bin/runrs-runr-agent -self-update -host-config=/etc/runrs-runr/host-agent.json -data=/var/lib/runrs-runr
Restart=on-failure
RestartSec=5s
KillMode=mixed
NoNewPrivileges=yes

[Install]
WantedBy=multi-user.target
`

const macInstaller = `#!/bin/sh
set -eu
[ "$(id -u)" -eq 0 ] || { echo "Run with sudo."; exit 1; }
[ "$(uname -s):$(uname -m)" = Darwin:arm64 ] || { echo "This bundle requires Apple silicon."; exit 1; }
state=/private/var/lib/runrs-runr-macos/state
developer=/Applications/Xcode.app/Contents/Developer
` + macCheckXcode + `
if [ -e /private/etc/runrs-runr/agent.json ]; then
  echo "A host agent is already configured. Check $state/launchd.out.log." >&2
  if [ ! -e "$state/host.crt" ]; then
    echo "For an expired invitation, use Operations > Hosts > Invite again, update /private/etc/runrs-runr/enrollment.code and run sudo launchctl kickstart -k system/com.runrs-runr.agent." >&2
  fi
  exit 1
fi
umask 077
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
{{PREPARE}}
agent=${1:?Pass the Apple silicon agent archive.}
runner=${2:?Pass the matching actions-runner-osx-arm64 archive.}
flutter=${3:?Pass the absolute path to the prepared arm64 Flutter SDK directory.}
[ -x "$flutter/bin/flutter" ]
tar -xzf "$agent" -C "$work" runrs-runr-agent
install -d -o root -g wheel -m 0755 /opt/runrs-runr /private/etc/runrs-runr /private/var/lib/runrs-runr-macos
install -d -o root -g wheel -m 0700 /private/var/lib/runrs-runr-macos/state
install -d -o root -g wheel -m 0711 /private/var/lib/runrs-runr-macos/work
[ ! -e /opt/runrs-runr/runner ] && [ ! -e /opt/runrs-runr/flutter ]
install -d -m 0755 /opt/runrs-runr/runner /opt/runrs-runr/flutter
tar -xzf "$runner" -C /opt/runrs-runr/runner
ditto "$flutter" /opt/runrs-runr/flutter
chown -R root:wheel /opt/runrs-runr/runner /opt/runrs-runr/flutter
chmod -R go-w /opt/runrs-runr/runner /opt/runrs-runr/flutter
install -o root -g wheel -m 0755 "$work/runrs-runr-agent" /opt/runrs-runr/agent
install -o root -g wheel -m 0600 "$bundle_dir/agent.json" "$bundle_dir/enrollment.code" "$bundle_dir/host-ca.crt" /private/etc/runrs-runr/
install -o root -g wheel -m 0644 "$bundle_dir/com.runrs-runr.agent.plist" /Library/LaunchDaemons/
` + macStartAgent

// Check ownership before installing any files. Only the agent, running
// its probes as the CI account, may execute tools from the app bundle.
const macCheckXcode = `check_xcode() {
  path=$(cd -P "$developer" && pwd -P) || exit 1
  app=${developer%/Contents/Developer}
  while :; do
    attrs=$(stat -f '%u %g %Lp' "$path") || exit 1
    set -- $attrs
    if [ "$1" != 0 ]; then
      case "$path" in
        "$app"|"$app/Contents"|"$developer")
          groups=$(id -G "$1") || exit 1
          case " $groups " in
            *" 80 "*) ;;
            *) echo "$path must belong to root or an administrator. Check the Xcode installation." >&2; exit 1 ;;
          esac ;;
        *) echo "$path must belong to root." >&2; exit 1 ;;
      esac
    fi
    if [ $((0$3 & 0002)) -ne 0 ] ||
       { [ $((0$3 & 0020)) -ne 0 ] && [ "$2" != 0 ] && [ "$2" != 80 ]; }; then
      echo "Unsafe write permissions on $path (gid=$2 mode=$3). Check the Xcode installation." >&2
      exit 1
    fi
    [ "$path" != / ] || break
    path=$(dirname "$path")
  done
}
check_xcode
`

const macStartAgent = `log="$state/launchd.out.log"
first=1
if [ -f "$log" ]; then first=$((1 + $(wc -l < "$log"))); fi
launchctl bootstrap system /Library/LaunchDaemons/com.runrs-runr.agent.plist
for attempt in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
  sleep 1
  if [ -s "$state/host.crt" ]; then echo "Host enrolled."; exit 0; fi
  [ -f "$log" ] || continue
  status=$(tail -n "+$first" "$log" | grep -E '"msg":"(host agent failed|host key ready for approval)"' | tail -n 1)
  case "$status" in
    *'"msg":"host agent failed"'*) echo "$status" >&2; break ;;
    *'"msg":"host key ready for approval"'*)
      echo "$status"
      echo "In Operations > Hosts, click the check mark and compare the fingerprint with key_sha256 above before approving."
      exit 0 ;;
  esac
done
echo "Enrollment not confirmed. Check $log and $state/launchd.err.log. The agent is installed and will retry." >&2
exit 1
`

const macService = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>com.runrs-runr.agent</string>
<key>ProgramArguments</key><array><string>/opt/runrs-runr/agent</string><string>-self-update</string><string>-host-config</string><string>/private/etc/runrs-runr/agent.json</string><string>-data</string><string>/private/var/lib/runrs-runr-macos/state</string></array>
<key>Umask</key><integer>63</integer>
<key>KeepAlive</key><true/>
<key>ThrottleInterval</key><integer>10</integer>
<key>StandardOutPath</key><string>/private/var/lib/runrs-runr-macos/state/launchd.out.log</string>
<key>StandardErrorPath</key><string>/private/var/lib/runrs-runr-macos/state/launchd.err.log</string>
</dict></plist>
`
