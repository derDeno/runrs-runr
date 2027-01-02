# runrs-runr
runrs-runr — A self-hosted controller for on-demand GitHub Actions runners across multiple organizations.

Start with [Linux profiles](#universal-linux-profiles) for new jobs. For existing jobs, see the [local wiki page](docs/wiki/Linux-runner-migration.md) and [migration checklist](docs/profilmigration.md). General and Android remain available. No retirement date has been set.

## Published images

| GHCR image | Linux platforms |
| --- | --- |
| [`ghcr.io/derdeno/runrs-runr-controller`](https://github.com/derDeno/runrs-runr/pkgs/container/runrs-runr-controller) | amd64, arm64 |
| [`ghcr.io/derdeno/runrs-runr-linux`](https://github.com/derDeno/runrs-runr/pkgs/container/runrs-runr-linux) | amd64, arm64 |
| [`ghcr.io/derdeno/runrs-runr-general`](https://github.com/derDeno/runrs-runr/pkgs/container/runrs-runr-general) | amd64, arm64 |
| [`ghcr.io/derdeno/runrs-runr-android`](https://github.com/derDeno/runrs-runr/pkgs/container/runrs-runr-android) | amd64 |

The [controller Compose file](compose.controller.yaml) and [client-image Compose file](compose.clients.yaml) pull the `dev` tags by default. Set `RUNRS_RUNR_TAG=latest` to use the images built on `main`.


## Set up the controller in a browser

Copy [compose.controller.yaml](compose.controller.yaml) to the Docker host. Choose the published port and a writable mount at `/state`. The example uses a Docker volume and publishes the port on loopback. To access the controller from another machine, publish its port on a reachable host interface, for example `"5014:8080"`. For a bind mount, make its contents writable by the controller user (UID and GID `10001` with standard Docker UID mapping).

```sh
docker compose -f compose.controller.yaml up -d --wait
```

Open the published address in your browser, such as `http://localhost:8082/` with the default mapping or `http://SERVER-IP:5014/` with the example remote mapping. The setup wizard opens directly for 15 minutes each time a controller without an administrator account starts. Set a password with at least six characters for `admin`. Restart the service to reopen the wizard if the window closes first. Once the administrator account exists, the initial setup stays closed across restarts. The remaining setup pages require sign-in and are available without a time limit.

Use the header or **Settings → Appearance** to choose English or German and a light, dark or system theme. Preferences are saved in the current browser.

After signing in, use these pages to finish setup.

1. In **Network**, enter the **Controller HTTPS address**, for example `https://ci.example.net`. The admin interface and GitHub webhooks use this address by default. Choose [a tunnel or direct HTTPS](#publish-the-controller) to make it reachable. Under **Admin access**, you can choose a separate private HTTPS address or keep direct HTTP access on the published port.
   Enter the **Agent HTTPS address** using the controller’s LAN IP and published port, for example `https://192.168.1.20:8082`. For agents at another site, use an address reachable over a VPN or private network. The controller serves agent TLS on the same TCP port as HTTP. Enrollment bundles include the CA that agents trust. If you proxy the agent connection, use TLS passthrough so the controller can verify agent certificates.
2. In **GitHub Apps**, create a GitHub App through GitHub’s registration screen or import an existing App. Install the App in each organization in GitHub, then select private repositories and choose or create a restricted runner group. The UI discovers installation, repository and group IDs. Use **Remove from controller** to remove a saved App and its installation settings locally, including after the App has been deleted on GitHub. Download the runrs-runr logo from the same page and upload it under the App’s **Display information** on GitHub. [GitHub App badges](https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/creating-a-custom-badge-for-your-github-app#creating-a-custom-badge)
3. Save resource budgets in **Runner profiles**. In **Host setup**, save the host with its platform and profiles. Select **Generate install command** and run the [one-time command](#install-a-managed-host) on that host. Compare the fingerprint with the agent log and approve it under **Hosts** within 15 minutes.
4. Turn on **Scheduling** in the top bar after checking the host report and GitHub connection. Run the example from **Test workflow** in a selected private repository. Pause starts and wait for cleanup before changing a running scheduler’s configuration.

Keep the mount when replacing or restarting the controller. The managed setup, App credentials, host CA and SQLite state all live there. Controller backups include the managed setup database. Restrict access to those backups as you would the original data. The [file-based deployment](#observe-github-actions-jobs-with-config-files) remains available for existing installations.

### Install a managed host

Prepare the host before generating the command. It needs `curl`, `sudo`, access to the agent HTTPS address and GitHub release downloads. Linux needs Docker, systemd and `sha256sum`. On Apple silicon, initialize Xcode, prepare a [Flutter SDK and standard CI accounts](#connect-a-native-macos-host) and have the absolute SDK path ready.

Copy the command from a trusted admin session and keep it private. It uses the controller's host CA to fetch `/install.sh` over HTTPS. The command works once and expires after 15 minutes or on controller restart. The script downloads the agent for the saved platform from the running controller's exact GitHub release, including the commit-specific tag for dev builds. On macOS it also downloads the Actions runner from that release. It verifies each SHA-256 checksum before extraction.

The controller needs access to the GitHub releases API. If there is no matching release, for example for a local build, use **Download enrollment bundle** and supply the [archives](#native-downloads) manually. Both methods create an enrollment invitation. If installation fails after fetching the script, revoke the outstanding invitation under **Hosts** or let it expire before trying again.

Open **Operations → Hosts** after installation. **Invited** means the controller is waiting for the agent to submit its key. When the status changes to **Pending approval**, click the check mark. Compare the fingerprint with `key_sha256` in the agent log and enter the value from the log if they match. The 15-minute window starts when the invitation is created.

If an installed host shows **Expired**, select **Invite again** in its row. Replace the contents of the existing enrollment file with the new code, preserving its permissions. Restart the agent and complete the fingerprint check. For hosts installed with the controller installer, use the following paths and commands.

| Platform | Enrollment file | Restart agent | Check fingerprint |
|---|---|---|---|
| Linux | `/etc/runrs-runr/enrollment.code` | `sudo systemctl restart runrs-runr-agent.service` | `sudo journalctl -u runrs-runr-agent -n 50` |
| macOS | `/private/etc/runrs-runr/enrollment.code` | `sudo launchctl kickstart -k system/com.runrs-runr.agent` | `sudo tail -n 50 /private/var/lib/runrs-runr-macos/state/launchd.out.log` |

### Update an enrolled agent from the controller

New managed Linux and Apple silicon installations enable `-self-update`. This lets a controller administrator install the agent shipped with the running controller's GitHub release. The service keeps its existing privileges, including root on macOS. Leave the flag out of the service arguments to manage binaries locally.

1. Turn off **Scheduling** in the top bar to pause new jobs globally, or select **Drain host** in **Operations → Hosts** to pause just one host. Either is sufficient. Wait for the host's jobs and reservations to clear.
2. Select **Update agent** (download icon) and confirm the host and controller version. The agent fetches the matching archive from GitHub over HTTPS, verifies the release SHA-256 checksum and restarts. No incoming connection to the host is needed.
3. Wait for **Agent updated** and a fresh report before resuming jobs with the same control. The global switch preserves individual host drain settings. A dev release can reuse an earlier agent build, so the version may stay the same. Enrollment, keys, profiles, runner images and caches stay in place.

The request expires after one minute without delivery. Once delivered, allow up to five minutes for confirmation. Pending requests and their status are held in controller memory. After a controller restart, check the reported build and agent log before retrying. A download can temporarily make the host appear offline.

#### Enable remote updates on an existing agent

For an older Linux or Apple silicon agent using the standard service paths, run one command on the host. Future updates only require the controller.

1. Turn off **Scheduling** in the top bar or select **Drain host** in **Operations → Hosts**. Keep the agent online and wait for its assignments and reservations to clear.
2. Select **Generate upgrade command** (terminal icon) in that host's row under **Operations → Hosts** or **Settings → Host setup**. Copy the command and run it on that host with `sudo` access. Keep it private. The download works once and expires in 15 minutes. Generate a new command if the controller restarts or its configuration changes.
3. Keep new jobs paused until a fresh report shows **Update agent** (download icon). Then resume jobs with the same control you used to pause them.

The script checks the platform, controller CA and enrolled host key with OpenSSL. It downloads the agent from the controller's release, checks its SHA-256 digest, adds `-self-update` to the existing service and restarts it. If the restart check fails, it restores the previous binary and service file. The command leaves enrollment, configuration, runner images, SDKs and caches in place.

**Manual fallback for custom services** — Drain the host, verify and extract the [agent archive](#native-downloads) from a release with this feature, then run `./runrs-runr-agent -self-update -version` to check support. Adapt the following paths to your service. Keep the existing configuration and state directory.

- **Linux** — Install with `sudo install -o root -g root -m 0755 ./runrs-runr-agent /usr/local/bin/runrs-runr-agent`. Add `-self-update` after the executable in `ExecStart` in `/etc/systemd/system/runrs-runr-agent.service`, then run `sudo systemctl daemon-reload && sudo systemctl restart runrs-runr-agent.service`. Use the unprivileged agent account.
- **macOS** — Stop the daemon with `sudo launchctl bootout system/com.runrs-runr.agent`. Install with `sudo install -o root -g wheel -m 0755 ./runrs-runr-agent /opt/runrs-runr/agent`. Add `<string>-self-update</string>` after the executable in the `ProgramArguments` array of `/Library/LaunchDaemons/com.runrs-runr.agent.plist`. Run `sudo launchctl bootstrap system /Library/LaunchDaemons/com.runrs-runr.agent.plist`.

The private state directory must have mode `0700`, belong to the service account and allow execution. The original executable starts the last confirmed binary selected by `agent-current` in that directory. A candidate becomes the default only after its first successful poll. If it exits before then, the service manager starts the previous version. To recover manually, stop the service, remove the flag and restart with a known-good installed binary. The **Agent build** in Hosts shows the running version. Running the original binary with `-version` shows the locally installed version.

### Update profiles on an enrolled Linux host

Use one agent per machine. **Runner slots** sets the total number of simultaneous runners on a Linux host (1–64). Leave it blank to inherit the default from **Network**. **Max. runners** sets each selected profile's share of that capacity. For example, on Linux x64, set the total to 3, General to 2 and Android to 1. Profile limits can add up to more than the total. The scheduler also checks available CPU, RAM, disk space and any lower limits under **Resource limits**. macOS keeps one slot.

The shared limit in **Runner profiles** applies across all hosts. If you request more runners than it allows, the host editor offers to raise that limit. Leave the checkbox clear to keep the shared limit. Existing host configurations default to one runner per profile.

1. Turn off **Scheduling** in the top bar and wait for active jobs to finish cleanup.
2. If two agents already run on the machine, identify the enrollment used by `runrs-runr-agent.service`. Drain the other enrollment and stop its separate service. The update only changes the managed service.
3. Before adding Linux Setup, Linux Docker, General or extra slots, upgrade the controller and [update the Linux agent](#update-an-enrolled-agent-from-the-controller) to the same release. Wait for a fresh host report and keep starts paused during the profile update.
4. Under **Settings → Host setup**, edit the host you are keeping and select its [profiles](#universal-linux-profiles) and runner limits. Only enable sudo and private Docker for trusted workflows. Save the host and choose **Update runner profiles** (layers icon) in the same row.
5. Run the one-time **Update runner profiles** command on that host within 15 minutes. Keep starts paused until a fresh report under **Operations → Hosts** shows the expected profiles and runner slots. Then resume starts.

The script uses OpenSSL to check the enrolled host key and verifies the controller CA. For General, it checks the installed agent for shared Docker budget support before pulling images. It then pulls the selected images, replaces `/etc/runrs-runr/host-agent.json` with the managed configuration and restarts the existing systemd service. Local edits are preserved only in `host-agent.json.bak`. If the restart check fails, the script restores the previous configuration, checks the service again and prints startup errors from the journal when available. The agent binary, enrollment, keys and caches stay in place. No new approval is needed.

If the journal says General requires “trusted Docker and separate daemon resources”, the installed agent predates shared Docker budgets. Keep **Scheduling** off, run **Generate upgrade command** on that host, wait for a fresh report, then generate a new **Update runner profiles** command.

### Publish the controller

Create the admin account on the private HTTP address before publishing it. Use a strong, unique admin password. The controller prompts visitors to sign in and verifies GitHub deliveries with the configured webhook secret. Set up the tunnel or direct HTTPS listener before saving the public address in **Network**. GitHub then sends events to `https://ci.example.net/webhooks/github/<app-name>`.

The admin interface is also reachable at the controller’s published HTTP port from the local network, for example `http://192.168.1.20:8082`. Use that address if the public domain or tunnel is unavailable. Publish this port on a LAN interface to reach it from another device.

- **Cloudflare Tunnel.** Add one published application for `ci.example.net` pointing to the controller’s HTTP address, such as `http://127.0.0.1:8082` when `cloudflared` runs directly on the Docker host. From another machine, use the controller host’s reachable LAN address and publish port `8082` there. Forward the whole hostname with its original `Host` header. Cloudflare’s `X-Forwarded-Proto` header lets you sign in over HTTPS before saving the public address. A Cloudflare Access policy is optional. [Set up a Cloudflare Tunnel](https://developers.cloudflare.com/tunnel/get-started/) · [Cloudflare request headers](https://developers.cloudflare.com/fundamentals/reference/http-headers/#x-forwarded-proto)
- **Direct HTTPS.** Point the domain’s DNS record directly to the server and allow inbound TCP port 443. For Cloudflare DNS, use **DNS only** for this record. Copy [compose.controller.https.yaml](compose.controller.https.yaml) beside the main Compose file and start both with the command below. The controller obtains and renews a certificate for its configured HTTPS hostname using [Let’s Encrypt](https://letsencrypt.org/docs/challenge-types/#tls-alpn-01). Enabling the HTTPS listener accepts the [Let’s Encrypt Subscriber Agreement](https://letsencrypt.org/repository/). The first connection may take longer while the certificate is issued.

  ```sh
  docker compose -f compose.controller.yaml -f compose.controller.https.yaml up -d --wait
  ```

For direct HTTPS outside Docker, use `-managed -public-https-listen=:443` with permission to bind port 443. Keep the existing HTTP and agent port on your local network. If you add Cloudflare Access or another access policy, allow GitHub deliveries to reach the webhook path without a browser login.

## Identify deployed versions

Published binaries and OCI labels use full versions such as `0.2.1` on both branches. The controller (including hostctl and statectl), host agent, optional central cache, Linux runner base, General and Android each have their own version. The Git revision is recorded separately. The GitHub Actions runner inside the images and native archives keeps its upstream version.

For version `0.2.0`, a dev build publishes `:0.2.0` and `:dev`. A stable release publishes `:0.2.0` and `:latest`. Once a stable release owns `:0.2.0`, a dev rebuild of that version updates `:dev` and leaves the stable tag in place. To pin an exact build, use a digest or a revision tag such as `:0.2.0-g123456789abc` for dev or `:0.2.0-g123456789abc-stable` for stable. The controller automatically selects a compatible Linux runner digest for new host bundles.

In **Settings → Controller → Offline timeouts**, set the host and runner timeouts independently from 5 to 3600 seconds. Both default to 15 seconds. Changes take effect without restarting the controller.

Both timers start when the controller receives a valid agent report. Once a host goes offline, all its runners appear offline in **Assignments** and the host details, and the scheduler stops assigning new jobs to that host. A shorter runner timeout can mark runners offline earlier. Both views refresh every four seconds.

The time since the last report updates every second. For a timeout, the offline timestamp is the last report time plus the current timeout. For runners, the shorter of the two timeouts applies. Runner timestamps appear only when the latest report includes that assignment. A reported exit has no timeout timestamp.

Open **Operations → Hosts** to compare the last reported agent builds, profiles and slot counts. The eye icon opens the full report. Select a host's slot count to view its runners and eligible waiting jobs.

**Operations → Runners** shows current runner instances, including offline instances from stale reports. GitHub selects a job at pickup. The overview links the job currently in progress and shows waiting jobs separately in queue order, with eligible hosts and wait reasons when available. Unused capacity has no runner instance. **Assignments** retains recent closed assignments and their history.

Linux profiles show the locally available image, its image ID and build, and the GitHub Actions runner version installed in it. The macOS profile reports the runner version from its local template. Older agents and images can show unknown version fields until they are updated. The controller build is shown under **Settings** and in the startup log. `hostctl -data=/state list` returns the host reports as JSON.

```sh
docker compose -f compose.controller.yaml exec runrs-runr-controller runrs-runr-controller --version
runrs-runr-agent --version
```

## Publish a stable release

Push to `dev` and verify the build. CI starts each component at the [initial version](VERSION) and records the assigned versions in an annotated Git tag for each distribution. To inspect the newest distribution in your checkout, run `git fetch --tags` and `git tag --merged HEAD --list 'builds/v*' --sort=-version:refname --format='%(refname:short) %(contents:subject)' | head -1`. The distribution number identifies the set of components and can differ from any individual version.

Merge the tested `dev` history into `main` with a merge commit or fast-forward so the build tag remains reachable. Open [Build and publish](https://github.com/derDeno/runrs-runr/actions/workflows/publish.yml), choose **Run workflow**, and select `main`. Stable builds reuse the component versions from `dev`. The GitHub release uses the distribution number, for example `v0.2.1`, and `:latest` advances after publication.

## Development builds and runner compatibility

Each changed component receives one bump per push, using the highest severity of the commits that changed its files. Use `fix:` for patches, `feat:` for minor versions, and `!` before the colon or a `BREAKING CHANGE:` footer for major versions. Unmarked code changes default to patch. For example, a `feat(controller):` commit touching only the web UI advances the controller from `0.1.2` to `0.2.0` and leaves the agent and runner versions alone. A shared host protocol change affects both controller and agent. Documentation and test changes alone leave all component versions unchanged.

A push to `dev` checks changes against each image's last published source revision and the last usable native prerelease. The controller, cache, Linux base, General and Android builds publish their own `dev` and immutable tags independently. Changes to the Linux runner base rebuild the Linux, General and Android images. Native controller programs, host agents and upstream runner archives are built independently. The native release is assembled when all selected archives are ready. Manual builds on `dev` and stable releases on `main` build the full set.

The agent and controller already negotiate the host protocol. Linux runner containers have a separate contract for the launch interface between the agent and the image. [The runner contract](internal/host/runner_contract) has one value shared by code and CI. A runner image index and its platform images declare it. Update that value when the launch interface changes incompatibly.

GHCR carries a current runner alias per channel and contract. When creating a Linux host bundle, the controller selects that alias for the host's architecture and records its immutable platform digest. Following a compatible runner update only requires generating a fresh bundle for a new host or switching an existing agent to a new compatible digest during maintenance. An agent validates the pinned image and contract before it starts a container. Existing profile configuration files without a contract field stay supported. Install the agent from the current native release when using the generated contract-aware bundles.

The first publication of a new runner contract makes its aliases available. Before then, downloading a Linux bundle using that contract returns an error. macOS keeps using the native runner archive supplied with the GitHub release.

## Native downloads

Open the newest **runrs-runr (dev)** [prerelease](https://github.com/derDeno/runrs-runr/releases?q=prerelease%3Atrue) or the [latest stable release](https://github.com/derDeno/runrs-runr/releases/latest) and choose your download under **Assets**. The first stable release becomes available after publishing from `main`. On `dev`, the release assembles changed programs with the unchanged archives from the preceding successful prerelease. Look at each binary's `--version` for its own build and revision.

The workflow deletes its temporary Actions artifacts after publishing the release and the GHCR images. Artifacts left by failed or cancelled runs expire after one day.

| Download | Use |
| --- | --- |
| `runrs-runr-agent-linux-*.tar.gz` | Native agent for Linux amd64 or arm64. Follow the [Linux host setup](#connect-a-native-linux-host) and pull its runner images from GHCR. |
| `runrs-runr-agent-darwin-arm64-*.tar.gz` | Native agent for Apple silicon. Use it with the `actions-runner-osx-arm64` archive in the [macOS host setup](#connect-a-native-macos-host). |
| `runrs-runr-controller-linux-*.tar.gz` | Native `runrs-runr-controller`, `hostctl`, and `statectl` for Linux amd64 or arm64. The controller image in GHCR also contains these programs. |
| `actions-runner-*.tar.gz` | Original GitHub Actions runner archives for Linux x64 and arm64 and macOS arm64, verified against pinned checksums. The release includes the runner's MIT license. Linux runner images already contain the runner. [Upstream GitHub Actions runner](https://github.com/actions/runner/releases) |

## Run the local simulation

The fixture queues two jobs from fictional organizations for one General runner slot. The controller stores jobs and assignments in SQLite. The agent records simulated starts on disk and reports completion and cleanup before the controller assigns the next job.

```sh
docker compose up --build --wait runrs-runr-controller
docker compose run --rm agent
docker compose logs runrs-runr-controller
```

In the controller log, the first assignment reaches `cleaned` before the second `slot reserved` entry. Restarting the controller and running the agent again with the same volumes leaves the queue drained. `GET http://127.0.0.1:8080/readyz` checks readiness.

The simulation endpoints are unauthenticated and intended for local use. Compose publishes the controller on loopback. Keep the controller database and agent start records together if you restart the simulation.

## Observe GitHub Actions jobs with config files

These instructions apply to the file-based deployment. For new Docker deployments, use [browser setup](#set-up-the-controller-in-a-browser).

The GitHub mode accepts signed job events, reconciles the job list through the REST API, and serves a read-only dashboard. It does not register or start runners. Jobs enter the dashboard when their labels match exactly one configured profile.

1. Copy [the example settings](examples/github.json) to `config/github.json`. Set the App client ID, installation IDs, organizations, repository IDs and names, and runner group IDs. One App can have multiple installations. Grant `Actions: read`, subscribe to `Workflow job`, and install the App on the repositories you want to observe. Later JIT provisioning will also require the organization permission `Self-hosted runners: write`. [GitHub webhook events](https://docs.github.com/en/webhooks/webhook-events-and-payloads#workflow_job) · [JIT configuration API](https://docs.github.com/en/rest/actions/self-hosted-runners)
2. Keep the App private key, webhook secret and dashboard password in separate files outside Git. Their paths are relative to the settings file unless absolute. The example expects them under the ignored `config/` directory. When using Docker, make these files readable by the container's service user (UID 10001).
3. Configure GitHub's HTTPS webhook URL as `https://<your-host>/webhooks/github/<app-name>`. Route that POST path through your HTTPS reverse proxy to port `8081`. Serve the dashboard on the private network behind HTTPS if accessed remotely. Both ports in the example are published to loopback.

```sh
docker compose -p runrs-runr-github -f compose.github.yaml up --build -d --wait
```

The file-based Compose deployment builds the controller locally by default. Keep the existing Compose project name to reuse its state volume.

Open `http://127.0.0.1:8082/` locally and sign in as `admin` with the password file's contents. Use `sync_interval` to configure the reconciliation interval. The default is one minute. **Overview** shows job counts and the last successful reconciliation per installation. **Jobs** lists open jobs and up to 50 completed jobs per repository. Select a count to filter by phase. The **Status** column shows the result once a job finishes.

Use **GitHub access** to test connections and select configured installations or repositories. **Hosts** handles enrollment and draining. Use the **Scheduling** switch in the top bar to pause or resume new jobs. Set resource policies under **Resource limits**. **Audit log** shows recent administrative actions. Add new GitHub App or installation references in `config/github.json` and restart the controller. Removing a repository from pilot scheduling also requires updating the effective GitHub runner group before another runner can be started for that installation.

The admin listener accepts local loopback access by default. For a private HTTPS reverse proxy, set `RUNRS_RUNR_ADMIN_ORIGIN` to the exact browser origin, preserve the `Host` header, and keep the GitHub webhook listener separate. Administrator changes are recorded with username and time. Controller and native-agent diagnostics are written to rotating files under their respective state directories.

## Connect a native Linux host

The host agent uses a separate HTTPS listener. The controller signs a host certificate after operator approval. The agent connects outbound, reports its local resources and assignment states, and renews its certificate before expiry. Enable this listener alongside either controller mode.

1. Provide a host CA certificate and signing key, plus a TLS server certificate and key. The server certificate must cover the controller hostname in the agent settings. Give the agent only the public CA certificate. Keep controller keys in protected files readable by the controller process.

   ```sh
   runrs-runr-controller -data=/state \
     -host-listen=0.0.0.0:8443 \
     -host-ca=/config/host-ca.crt -host-ca-key=/config/host-ca.key \
     -host-cert=/config/controller.crt -host-key=/config/controller.key
   ```

   Keep this listener on the host network. If routing it through a proxy, use TLS passthrough so the controller can verify the agent certificate. The GitHub webhook listener remains separate.

2. On the controller, create a 15-minute invitation. Transfer the resulting private file to the Linux host.

   ```sh
   umask 077
   hostctl -data=/state invite linux-01 > enrollment.code
   ```

3. [Pull the images for this host](#prepare-linux-client-images). Install the [Linux agent download](#native-downloads) to `/usr/local/bin/runrs-runr-agent` or build it from source. Copy [the agent settings](examples/host-agent.json), its CA certificate, and the invitation into the agent configuration directory. The agent runs as a native Linux process with access to the local Docker socket and the filesystem containing Docker data. Use the same state directory across restarts. The [systemd example](examples/runrs-runr-agent.service) uses `/etc/runrs-runr` and `/var/lib/runrs-runr`.

   ```sh
   go build -o /usr/local/bin/runrs-runr-agent ./cmd/agent
   runrs-runr-agent -host-config=/etc/runrs-runr/host-agent.json -data=/var/lib/runrs-runr
   ```

4. Compare the public key fingerprint in the agent log with the pending host shown by `hostctl list`, then confirm the enrollment. After the first successful poll, remove the invitation file from the agent. To revoke access, use `hostctl -data=/state revoke linux-01`.

   ```sh
   hostctl -data=/state list
   hostctl -data=/state approve linux-01 VERIFIED_FINGERPRINT
   ```

Each host defaults to one execution slot. Local profiles select a prebuilt image and set CPU, memory, and disk requirements. The agent passes the JIT configuration through standard input and keeps assignment state in its SQLite journal. A launch it cannot verify keeps the slot reserved for operator review. The versioned Linux image uses the published GitHub runner archives and checksums. [GitHub runner release](https://github.com/actions/runner/releases/tag/v2.339.1)

## Run a two-organization pilot

Upgrade the controller and agent together for host polling protocol v2. Pilot scheduling is enabled by providing `-pilot-config`.

1. Use one private test repository in each organization. Configure each pilot runner group with selected repositories, allow exactly that organization's test repository, and leave public repository access disabled. Keep workflow changes and dispatch permissions under trusted operators. Use a manually dispatched job that targets the pilot group and requires no repository token permissions. [Runner group settings](https://docs.github.com/en/actions/how-tos/manage-runners/self-hosted-runners/manage-access)
2. Fill in the installation IDs, repository IDs and group IDs in `config/github.json`. The app needs repository `Actions: read`, the `Workflow job` webhook subscription, and organization `Self-hosted runners: write`. Copy [the pilot example](examples/pilot.json) to `config/pilot.json` and set the approved installations, enrolled host names, per-profile budgets, and an idle timeout. Set up the webhook HTTPS route and the host listener certificate before dispatching jobs. [GitHub JIT configuration](https://docs.github.com/en/rest/actions/self-hosted-runners#create-configuration-for-a-just-in-time-runner-for-an-organization)
3. Use a single shared Linux slot for the first run. The [manual workflow](examples/pilot-workflow.yml) targets `rr-pilot` and `rr-linux` and verifies that the job has neither sudo access nor a Docker socket. Match the group name to your pilot group. Use the [single-profile agent](examples/host-agent.json) and [scheduler](examples/pilot.json) together. Changing only the workflow can leave jobs waiting. The controller checks the group's repository list and the returned runner labels before sending any JIT configuration. Set `RUNRS_RUNR_HOST_BIND` to the controller's private interface address if agents connect from another host.

   ```sh
   docker compose -p runrs-runr-github -f compose.github.yaml -f compose.pilot.yaml up --build -d --wait
   ```

4. Dispatch two jobs from one organization, then one from the other. Verify that the two older jobs receive slots first and each later reservation follows cleanup. Cancel one waiting job and restart the controller during another build with its state volume attached. Record runner IDs, actual job IDs, release timestamps and API usage. Finally, use a harmless manually dispatched job from a private test repository outside the group to verify GitHub's access restriction. Cancel that job once its waiting state is verified.

**Assignments** shows persisted reservations and the job GitHub actually assigned. If a JIT request loses its response, the controller searches by the reservation's runner name before it releases the slot. A runner that never receives a job has its routing label removed, then the controller checks again after GitHub's pickup window before requesting an idle stop. [GitHub runner routing](https://docs.github.com/en/actions/reference/runners/self-hosted-runners#routing-precedence-for-self-hosted-runners)

The controller allocates available slots in FIFO order across organizations. It uses GitHub's job creation time when available and the first observation time otherwise. Jobs whose profile or resource requirements cannot be met keep waiting while eligible jobs use free capacity. GitHub selects the actual matching job for each runner.

## Universal Linux profiles

The three Linux profiles share one Ubuntu 24.04 image for each architecture. Host setup resolves one digest and pulls it once. New hosts default to `rr-linux`. Upgrading preserves the selections and resource limits of existing hosts.

| Workflow label | Passwordless sudo | Private Docker daemon | Local package caches |
|---|---|---|---|
| `rr-linux` | No | No | None |
| `rr-linux-setup` | Yes | No | npm and pip |
| `rr-linux-docker` | Yes | Yes | npm and pip |

Use one label per job. The image contains Git, curl, archive tools, jq, OpenSSH and the Docker CLI with Compose and Buildx. Only Docker jobs get a socket. The job starts as `runner` with a writable, job-local tool directory at `/opt/hostedtoolcache`. Use setup actions and your lockfile to install project tools. For example, a Node project with `.nvmrc` and Playwright in its dependencies can use the following job.

```yaml
jobs:
  browser:
    runs-on: rr-linux-setup
    steps:
      - uses: actions/checkout@v6
      - uses: actions/setup-node@v6
        with:
          node-version-file: .nvmrc
          package-manager-cache: false
      - run: npm ci
      - run: npx playwright install --with-deps chromium
      - run: npx playwright test
```

For Python, use `actions/setup-python` and install the project's requirements. Use `sudo apt-get update` before installing system packages in Setup or Docker. Installed tools and system changes disappear with the job. Download caches remain separated by installation, profile, architecture, toolchain and slot.

The two new profiles require an updated agent and a Linux image with the universal capability label. Host setup checks the reporting agent, the running service and the downloaded image before replacing an enrolled host's configuration. The agent withholds incompatible profiles from scheduling. The existing `rr-linux` profile remains usable with older bundles.

**Trust boundary.** Only enable Setup, Docker or General when all repositories allowed to target that runner group are trusted. A workflow can choose any enabled label available to its group. Docker jobs use a privileged private daemon and share the job's CPU and RAM limits. Keep untrusted workflows on separate infrastructure.

## Optional central cache

### Optional Playwright cache

The [pilot guide](docs/universelle-runner-und-cache.md#pilotbetrieb-für-phase-3) covers TLS, the separate controller API and recovery. The cache is off by default. To build it locally, run `docker buildx bake cache` and set `RUNRS_CACHE_IMAGE=runrs-runr-cache:local`. Enable the `cache` profile in `compose.controller.yaml` only after configuring the certificate, management token and private network.

In **Settings → Central cache**, enter the runner-facing HTTPS origin and select **Preferred** on the pilot hosts. Update the agent first, then apply the host profile update and check the reported origin. The agent sets `PLAYWRIGHT_DOWNLOAD_HOST` only after a successful health check. Project-level environment variables can override it. Install Playwright's system dependencies separately. The cache does not handle private registries, Docker builds or separate job containers.

For native Linux guests, set a separate Playwright policy for each Proxmox pool on the same page. **Off** is the default. **Preferred** permits direct downloads during temporary outages. **Required** blocks registration if the check fails. Update the agent in the VM template before enabling either mode. See the [guest cache guide](docs/cache-pilot.md#native-linux-gäste).

For opt-in npm, Ubuntu APT, PyPI and Node.js downloads, see the [source configuration and pilot measurements](docs/cache-pilot.md). Each source requires an explicit catalog entry and workflow configuration. Leave private registries and project credentials out of these probes.

## Prepare Linux client images

Run the matching `pull` command on the Docker host that runs the native agent. Enable one or more profiles per host.

```sh
docker compose -f compose.clients.yaml --profile linux pull
docker compose -f compose.clients.yaml --profile linux-setup pull
docker compose -f compose.clients.yaml --profile linux-docker pull
docker compose -f compose.clients.yaml --profile general pull
docker compose -f compose.clients.yaml --profile android pull
```

Linux and General support amd64 and arm64. Use Android on Linux amd64. Setup, Docker, General and Android pull a helper image for cache maintenance. Docker and General also use it to start the private daemon. The [agent](examples/linux-profiles-agent.json), [scheduler](examples/linux-profiles-pilot.json) and [GitHub](examples/github.json) examples show the matching profile names and labels. Remove unused profiles and use the image tags or digests you pulled. A macOS host follows the [native agent setup](#connect-a-native-macos-host).

## General and Android profiles

See the [local migration guide](docs/profilmigration.md) for profile selection, prerequisites and rollback. For VM pools, use the manual [single-job VM comparison](examples/pilot-vm-migration.yml) and [retirement evidence checklist](docs/profilmigration.md#phase-8--von-containern-zu-vm-pools). The manual [General comparison](examples/pilot-general-migration.yml) and [Flutter Android check](examples/pilot-android-migration.yml) are examples only.

To build the images from source, run the following on a Linux Docker host and use the resulting tags in the agent settings. The Android image targets Linux x64 and accepts the Android SDK licenses during the build.

```sh
docker build -t runrs-runr-linux:2.339.1 images/linux
docker build -f images/linux/general.Dockerfile -t runrs-runr-general:2.339.1-node24.12.0 images/linux
docker build -f images/linux/android.Dockerfile -t runrs-runr-android:2.339.1-flutter3.50.1 images/linux
docker pull docker:29.10.2-dind
```

Keep `rr-general` for existing trusted workflows that depend on the preinstalled toolchain. For new jobs, select `rr-linux` for user-level setup, `rr-linux-setup` for system packages or `rr-linux-docker` for Docker builds, Compose and services. Keep Flutter Android builds on `rr-android` until the project passes the [APK and licensing checks](docs/profilmigration.md#android-vor-der-umstellung-prüfen). The runner starts as `runner` with passwordless `sudo` inside the job container. Changes to installed packages last for one job. The runner uses containers on a shared Linux host, so it has a different isolation model and tool inventory from GitHub's `ubuntu-latest` VM.

General includes Node.js 24.12.0, npm, Python, FFmpeg, Playwright Chromium 1.62.1, Docker CLI with Compose and Buildx, GitHub CLI, jq, build-essential, rsync, wget, zip and unzip. Match the repository's Playwright lockfile to the installed browser. The agent reports the full job CPU limit in `RUNRS_RUNR_CPUS`. For example, use `npm run test:e2e -- --workers="$RUNRS_RUNR_CPUS"` and reduce the worker count if other services need CPU at the same time.

Android includes Flutter 3.50.1 with Dart, JDK 21, Android APIs 34 through 36, Build Tools 36.0.0, NDK 28.2.13676358, and CMake 3.22.1.

On an existing host, [upgrade the Linux agent and apply the profile update](#update-profiles-on-an-enrolled-linux-host) to pull the new General image. The new agent starts Docker for every profile with `cache_kind: "general"`, including older configurations with `trusted_docker: false`. Use Linux base for jobs that should have neither Docker nor passwordless sudo.

Use the [agent example for both profiles](examples/linux-profiles-agent.json) and the [matching controller example](examples/linux-profiles-pilot.json). The managed agent and runner use UID and GID 10001 for their shared workspace and cache files. The example allows one General job and one Android job concurrently, with one job per profile on each host. Size CPU, RAM and free-disk thresholds for the actual host. The General budget includes the private Docker daemon.

For file-based configuration, the Linux agent uses `parallel` for the total and `profiles.general.parallel` for the local General limit (default 1). In the pilot configuration, `host_slots` overrides `parallel_per_host` by host name, and `profile_slots` optionally caps each host and profile, for example `{"linux-01":{"general":2,"android":1}}`. The controller also enforces the agent's reported capacity and the shared `profiles.general.parallel` limit. Concurrent runners on the same profile have separate writable caches, including Docker storage. Later jobs can reuse freed caches.

### General on x64 and ARM64

Use the [Bake target](docker-bake.hcl) to build the General image for `linux/amd64` and `linux/arm64` under one registry tag. The builder needs to support both platforms through native workers or emulation. Docker selects the platform variant when pulling. The same `rr-general` label and image reference work on both hosts. Package caches stay separate by architecture. On ARM64, configure the `general` profile and advertise `general` for that host in the pilot settings. [Docker multi-platform builds](https://docs.docker.com/build/building/multi-platform/)

```sh
docker buildx create --name runrs-runr-builds --driver docker-container
export GENERAL_IMAGE=registry.example.net/ci/runrs-runr-general:2.339.1-node24.12.0
docker buildx bake --builder runrs-runr-builds --file docker-bake.hcl --push general
docker buildx imagetools inspect "$GENERAL_IMAGE"
```

Pull that tag and `docker:29.10.2-dind` on each runner host before enabling the profile. Set `profiles.general.image` to the shared tag. The agent requests the native Linux platform and uses the locally available images.

For standalone local builds, choose separate tags and load one platform at a time.

```sh
docker buildx bake --builder runrs-runr-builds --file docker-bake.hcl --load \
  --set '*.platform=linux/amd64' --set 'general.tag=runrs-runr-general:2.339.1-node24.12.0-x64' general
docker buildx bake --builder runrs-runr-builds --file docker-bake.hcl --load \
  --set '*.platform=linux/arm64' --set 'general.tag=runrs-runr-general:2.339.1-node24.12.0-arm64' general
```

### Docker and Buildx on General

Each General job has one CPU and memory budget. The runner, its Docker daemon and nested containers share a parent Linux cgroup. With the default 2 CPUs and 3 GiB, a build can use idle capacity from the runner and vice versa. Concurrent jobs have independent limits. Docker must support the CPU and memory controllers through the systemd or cgroupfs driver. The agent refuses to start the runner if it cannot apply the shared limits.

For [file-based deployments](examples/linux-profiles-agent.json), set `cache_kind` to `general` and specify a cache version. The agent defaults to `docker:29.10.2-dind` unless `docker_image` specifies another local image. Pull that image before starting the agent. Remove legacy `trusted_docker`, `docker_memory_bytes` and `docker_millicpus` settings. The agent still reads older files and ignores those values.

Run `docker version` in a workflow to check that both the client and server are available. The agent sets `DOCKER_HOST=unix:///rr-engine/docker.sock`. The General image also links `/var/run/docker.sock` to that private socket. The job has no mount of the host Docker socket.

The agent starts a privileged Docker daemon for each General assignment on the host. Its socket and network namespace belong to the assignment. The job and daemon share `/runner/_work` so checkout mounts and published ports such as `127.0.0.1:5432` work for nested containers. Workflows using this profile need trusted repositories and operators. The agent removes the assignment's containers, networks, volumes and images from that daemon before removing the workspace. Its dedicated builder cache is pruned before the next build for entries unused for 24 hours. [Build cache pruning](https://docs.docker.com/reference/cli/docker/builder/prune/)

### Independent Linux profile settings

Controller-generated bundles keep the existing profile names and agent configuration. In a file-based Linux deployment, you can optionally replace a profile's `cache_kind` with `execution` after updating the agent. For example, these fields enable two local package caches without sudo or a job Docker daemon. Keep the existing image and resource fields.

```json
{
  "execution": {
    "sudo": false,
    "docker": false,
    "caches": { "npm": true, "pip": true }
  },
  "cache_version": "v1"
}
```

Omitted capabilities default to off. The available caches are `npm`, `pip`, `pub` and `gradle`. Using any of them or a private Docker daemon requires a `cache_version`, an agent running as UID and GID 10001, and the local cleanup helper image. Changing the execution settings starts a new storage namespace. Drain the host before switching formats. Older agents reject `execution`.

Only enable sudo or Docker for trusted workflows. Explicit sudo requires an image that advertises sudo support. Docker uses the same privileged private daemon and shared resource limits as General, even when sudo is off. Only set `docker_image` for Docker-enabled profiles. The agent rejects configurations that specify both `execution` and a nonempty `cache_kind`.

### Package caches and runner tooling

npm, pip, Pub and Gradle reuse host caches isolated by GitHub installation, profile, architecture and toolchain version. Each job gets a fresh workspace, Pub home and Gradle home. Their download directories are linked to the local cache. Use **Resource limits** to set cache budgets and maximum idle age. When the workspace filesystem runs low, the agent reclaims inactive namespaces in order of last use and measures free space again. A namespace held by a job stays in place. Put build output in the job workspace and keep project images and Compose services in the assignment's Docker daemon.

To update runner tooling, bump the version and checksums in `images/linux/fetch-actions-runner.sh` and the matching `GITHUB_RUNNER_VERSION` in `images/linux/Dockerfile`. Rebuild the profiles with `--build-arg RUNNER_BASE=<base-tag>` and test the new images before changing the agent configuration. Bump `cache_version` when changing incompatible tools. For general projects with Docker and browser tests, verify repository lockfile versions and port requirements before rollout.

## Connect a native macOS host

Use a Mac with Apple silicon. Each Mac serves one `macos` assignment at a time across its configured GitHub installations. Use one dedicated standard local CI account per installation. Keep those accounts signed out and reserve them for runrs-runr. The `launchd` service runs as root to start processes under the assigned account and clean up its remaining processes. Build steps run under the CI account. Configure the pilot for private repositories and trusted operators. CPU, RAM and disk thresholds control admission on macOS.

1. Install Xcode in `/Applications`, complete its initial setup and make the iOS SDK available. Set `developer_dir` in the agent settings to the Xcode developer directory. The agent reports Xcode, Swift and Flutter versions and opens the slot when the toolchain is ready. Set `extra_path` to trusted tool directories if your workflows need additional tools. [Xcode command-line tools settings](https://developer.apple.com/documentation/xcode/configuring-command-line-tools-settings)

   The installer checks `/Applications/Xcode.app/Contents/Developer` and its parents. The app, `Contents` and `Developer` may belong to root or an administrator. Leave the app ownership intact. The surrounding directories and custom tool paths must remain root-controlled. Group write access is allowed only for wheel or admin. The agent runs Xcode, Swift and SDK checks with an idle CI account and a temporary home. If an older agent rejected an administrator-owned app, update the agent binary, [renew the invitation if expired](#install-a-managed-host) and restart the service.

2. Download `actions-runner-osx-arm64-*.tar.gz` from the [same release as the agent](#native-downloads) and prepare an arm64 Flutter SDK. Verify the runner archive checksum against the upstream release and extract it without configuring or registering it. Run `flutter precache --ios` and `flutter --version --machine` before placing that SDK in its root-owned template directory. Keep both template trees controlled by root. The agent copies the runner and Flutter SDK into each job, using filesystem cloning on APFS when possible. [GitHub runner release](https://github.com/actions/runner/releases/tag/v2.339.1)
3. Extract the [`darwin-arm64` agent archive](#native-downloads) or compile the binary on the Mac. Create the service directories and copy and edit the [agent settings](examples/macos-agent.json). Set the controller's HTTPS origin and map each installation ID to its dedicated account. Install the CA and enrollment files with the configuration. Use `hostctl -data=/state invite mac-01` on the controller to issue the enrollment code.

   ```sh
   # Skip the build command if you extracted the agent archive.
   CGO_ENABLED=0 go build -o ./runrs-runr-agent ./cmd/agent
   sudo install -d -o root -g wheel -m 0755 /opt/runrs-runr /private/etc/runrs-runr /private/var/lib/runrs-runr-macos
   sudo install -d -o root -g wheel -m 0700 /private/var/lib/runrs-runr-macos/state
   sudo install -d -o root -g wheel -m 0711 /private/var/lib/runrs-runr-macos/work
   sudo install -o root -g wheel -m 0755 ./runrs-runr-agent /opt/runrs-runr/agent
   ```

4. Install the [LaunchDaemon](examples/com.runrs-runr.agent.plist) after configuring the paths. Compare its reported fingerprint with `hostctl list` and approve it with `hostctl -data=/state approve mac-01 VERIFIED_FINGERPRINT`. Remove the invitation file after successful enrollment. [Apple LaunchDaemons](https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/DesigningDaemons.html)

   ```sh
   sudo install -o root -g wheel -m 0644 examples/com.runrs-runr.agent.plist /Library/LaunchDaemons/com.runrs-runr.agent.plist
   sudo launchctl bootstrap system /Library/LaunchDaemons/com.runrs-runr.agent.plist
   sudo launchctl print system/com.runrs-runr.agent
   ```

5. Add the Mac and profile from the [pilot settings](examples/macos-pilot.json) to the current pilot configuration and map `macos` to `rr-macos` in the GitHub settings. Keep the existing Linux hosts and profiles in the configuration. For the pilot, dispatch an unsigned iOS build manually in an approved test repository.

Each job has its own home, temp directory and working tree. Pub downloads and SwiftPM caches persist per installation and toolchain cache version. Pass `-clonedSourcePackagesDirPath "$RUNRS_RUNR_SWIFT_PACKAGES"` and `-derivedDataPath "$RUNRS_RUNR_DERIVED_DATA"` when calling `xcodebuild` directly. Use `$RUNRS_RUNR_KEYCHAIN` for job-scoped keychain files. Job cleanup removes the private home including those keychain files and derived build data. Bump `cache_version` when changing the toolchain. Drain the Mac and let the job finish before changing the account mappings or service directories.

Self-managed hosts keep their persistent agent alongside VM pools. An unresolved runner state or failed cleanup blocks new assignments across all slots on that host. See [host isolation and cleanup recovery (German)](docs/selbst-verwaltete-hosts.md).

## Linux template checks

In Infrastructure → Templates, use **Edit manifest** to set resource minima, required tools and optional binary checksums. The [template test](docs/template-pruefung.md) uses one disposable VM without JIT registration. Approval requires a successful report and confirmed deletion. Existing basic manifests keep their current behavior.

The [guest trust guide](docs/gast-vertrauen.md) covers Docker and sudo in disposable Linux VMs, repository approval, available RAM and the optional runner time zone. Guests default to unprivileged execution.

Use **Read provider inventory** in Infrastructure → Providers to compare visible targets. **Choose automatically** fills in a proposed placement for review. The [inventory and hardware guide](docs/provider-inventar.md) explains how to select a template, set socket topology, require the Proxmox NIC firewall flag and leave free space for other workloads.

Automatic pools support [VM renewal and per-stage time limits](docs/vm-pools-web.md#vm-lebenszyklus-und-zeitlimits). Reserve and VM age limits prevent new assignments after expiry. Set the separate job runtime limit only if the controller should stop an active runner.

## Additional VM pilots

The managed controller supports [local and remote libvirt/KVM pools](docs/libvirt-pilot.md#webverwaltung-und-automatische-skalierung) alongside Proxmox. On a Linux KVM host with virsh, set `RUNRS_LIBVIRT_ROOT` to a dedicated directory containing `templates` and `pools`. For [remote hosts](docs/libvirt-pilot.md#remote-kvm-über-ssh), set `RUNRS_LIBVIRT_REMOTES` on the controller and run the same controller binary as a restricted SSH helper on each host. Check and approve the RAW template in Infrastructure before enabling automatic scaling.

The separate CLI pilot runs one explicitly approved Linux VM in its own controller process. It requires a dedicated state directory, GitHub installation, label and guest network. Start with the [example plan](examples/libvirt-pilot.json). The [virtual Mac evaluation](docs/virtuelle-macs.md) is a test plan for Apple hardware. Existing physical Mac hosts remain available.

## Back up and restore controller state

Stop the controller and finish open `hostctl` commands. Create private key files once in a protected directory outside the data volume. Set `RUNRS_PROVIDER_KEY_FILE` for the managed controller if you use Proxmox. Only the operator needs the separate backup key. Keep recovery copies of the keys apart from the volume and archives.

```sh
statectl -data=/state keygen /keys/provider-v1.key
statectl -data=/state keygen /keys/backup-v1.key
export RUNRS_PROVIDER_KEY_FILE=/keys/provider-v1.key
export RUNRS_BACKUP_KEY_FILE=/keys/backup-v1.key
# Only when upgrading an existing provider-secrets/ directory
statectl -data=/state migrate-secrets
```

Migration verifies the encrypted vault before removing the old token files. Keep a protected copy of the previous state until the upgrade has been verified. See the [migration and rotation guide](docs/geheimnisse-und-backups.md).

```sh
statectl -data=/state backup /backups/controller.sio
statectl -data=/state verify /backups/controller.sio
statectl -data=/restored-state restore /backups/controller.sio
```

Backups now require a key and include the SQLite databases and referenced Proxmox credentials. Restore uses the archive's backup key and encrypts the recovered tokens under the destination provider key. For trusted historical plaintext archives use `restore-legacy` explicitly, then supply and migrate the matching legacy token directory. Preserve external configuration and keys separately.

Restore into an empty volume, then start the controller with the recovered volume and the matching configuration and keys. Restored state pauses new starts and invalidates stored host reports and pending invitations. Verify the fresh reports, runner registrations, and any access changes made since the backup in Administration before resuming starts. Keep agent state directories on their original hosts.

For managed Proxmox pools, stop the previous controller and configure the destination provider key. Leave scheduling paused. Under **Infrastructure → Recovery**, check the inventory against Proxmox and GitHub, then release the restore lock. The controller checks again before allowing writes. Resume scheduling separately. See the [VM pool operations guide](docs/vm-pools-web.md#freigabe-nach-backup-restore).

## Build the web UI and run the tests

The controller serves a Vue 3 single-page application. Docker and the release workflow build it automatically. For a local build, install Node.js 24 and Go 1.26, then run these commands from the repository root. Rebuild the UI after editing it so the next Go build embeds the updated files.

```sh
npm --prefix internal/webui ci
npm --prefix internal/webui test
npm --prefix internal/webui run build
go test ./...
go build ./cmd/runrs-runr-controller
```

The resulting controller binary serves the compiled assets directly. Node.js is only needed during development and builds. For live editing, run a local controller on port 8080, start `npm --prefix internal/webui run dev` and open `/setup` or `/login` on the Vite server.

The browser reads JSON from `/api/overview`, `/api/jobs`, `/api/assignments` and the corresponding `/api/admin` paths. Writes use same-origin form-encoded POST requests with the existing session and CSRF checks. The host enrollment download returns a gzip archive. When using a reverse proxy, forward `/api/`, `/static/` and `/assets/` to the private controller and disable response buffering for `/api/events`. This authenticated event stream checks for dashboard or host changes every four seconds.

The tests use temporary SQLite databases, local HTTP and TLS servers, and a simulated runner. They require no GitHub credentials or runner registration. On a Linux Docker host, an optional test also checks the real container lifecycle with intentionally unusable runner configuration.

```sh
RUNRS_RUNR_TEST_IMAGE=runrs-runr-linux:2.339.1 go test -run TestDockerRunnerLifecycle ./internal/host
```

To check all three Linux policies with a single image, run the following on an isolated Linux Docker host as the agent user. The Setup test downloads an Ubuntu package. The Docker test starts a privileged private daemon.

```sh
docker pull docker:29.10.2-dind
printf '%s\n' 'FROM runrs-runr-linux:2.339.1' \
  'ENTRYPOINT ["/bin/sh", "-ec", "while :; do sleep 1; done"]' | docker build -t runrs-runr-linux-test -
RUNRS_RUNR_TEST_UNIVERSAL=runrs-runr-linux-test RUNRS_RUNR_TEST_DATA="$(mktemp -d)" \
  go test -v -run TestUniversalLinuxProfiles ./internal/host
```

Run the optional managed General tests as the agent user with access to the Docker socket and an isolated directory on the same Linux host as Docker. The shared budget test starts two jobs, checks their cgroup limits and exercises memory above the former half-budget. The APT test installs `hello` from Ubuntu and checks cleanup of root-owned files. The Docker lifecycle test uses local PostgreSQL and registry images and a loopback registry for its push test.

```sh
docker pull docker:29.10.2-dind
docker pull postgres:16-alpine
docker pull registry:3
printf '%s\n' 'FROM runrs-runr-general:2.339.1-node24.12.0' \
  'ENTRYPOINT ["/bin/sh", "-ec", "while :; do sleep 1; done"]' | docker build -t runrs-runr-general-test -
RUNRS_RUNR_TEST_GENERAL=runrs-runr-general-test RUNRS_RUNR_TEST_DATA="$(mktemp -d)" \
  go test -v -run TestManagedGeneral ./internal/host
```

The native worker fixture exercises process isolation, restart recovery, cancellation and scoped cache reuse with fake runners in an isolated Linux test container. Run it as root inside that container.

```sh
RUNRS_RUNR_TEST_NATIVE=1 go test -v -run TestNativeWorkerLifecycle ./internal/host
```
