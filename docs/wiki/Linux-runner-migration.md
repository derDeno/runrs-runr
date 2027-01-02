# Linux runner migration

General and Android remain available. No retirement date has been announced. Keep the existing profiles enabled while you compare jobs. The central cache is optional and can be evaluated independently.

## Moving to VM pools

Use [one manual VM comparison](../../examples/pilot-vm-migration.yml) on the same commit as the existing job. Start with unprivileged Node jobs, then compare setup, dedicated rootless Docker and finally Android. Keep the existing workflow, label, configuration, image digest and runner contract available together. If a comparison regresses, restore the previous workflow and label and drain the affected pool.

Record the pool revision, template digest, run IDs and rollback evidence in the [inventory](../../examples/profile-migration/inventory.json). The [offline review](../../examples/profile-migration/retirement.py) checks supplied evidence only. Confirm all teams and rare jobs, the announced deadline, empty queues, closed reservations and resolved VM cleanup before considering removal in a separate breaking release.

## Choose a profile for each job

| Job needs | Label | What to provide in the workflow |
|---|---|---|
| User-level tools, compilation or unit tests | `rr-linux` | Select tool versions and install dependencies from the lockfile. |
| System packages or browser dependencies | `rr-linux-setup` | Install packages with sudo. For Playwright, install the browser and its system dependencies. |
| Docker builds, services or Compose | `rr-linux-docker` | Use the job's private daemon. Keep credentials and build output inside the job. |
| Preinstalled General tools during migration | `rr-general` | Record the tool versions the job relies on before moving it. |
| Flutter Android builds | `rr-android` | Keep the x64 profile until the project passes the Android checks below. |

The three universal profiles share one Linux image. The agent determines the privileges of each job. Restrict groups offering sudo or a private Docker daemon to trusted repositories. A workflow with access to the group can choose any available label.

## Try one job

1. For a new file-based pilot, use `examples/github.json`, `examples/pilot.json` and `examples/host-agent.json` together. Set the actual installation, repository, group and host IDs. The single Linux slot matches `examples/pilot-workflow.yml`. Run `go test ./examples` locally to check the example configurations.
2. For a migration, keep the old labels alongside the new ones. The pair `examples/linux-profiles-agent.json` and `examples/linux-profiles-pilot.json` shows a two-slot x64 host. On ARM64 omit Android from the agent and the host's advertised profiles. For managed hosts, pause starts, drain jobs, update the agent and apply the profile update. Confirm the new image, slots and profiles in **Operations → Hosts** before resuming.
3. Copy the relevant manual workflow from `examples/` and its `examples/profile-migration/` files into a trusted pilot project. Put the workflow under `.github/workflows/` and adjust the group. In `pilot-general-migration.yml`, select a single `workload` or keep `all` for the full container matrix. Compare the same commit with `legacy` enabled and disabled. Then compare the actual project jobs, including cold and warm runs.
4. For Android, verify licensing, the approved SDK archive and checksums, Flutter, JDK, SDK, NDK, CMake and the Gradle wrapper against the project. Run `pilot-android-migration.yml` on x64 with `candidate` disabled, then enabled. Require passing project tests and a valid APK from both runs. A Flutter bundle only checks part of the build.
5. Record the repository, workflow, trigger, owner, old and new labels, run IDs and rollback commit in the project inventory. Change production routing only after acceptance.

## If a job waits or fails

Check **Operations → Runners** for eligible hosts and wait reasons. Compare the group, label, host report, architecture and resource limits. Check **Assignments** for the actual GitHub job and cleanup. Restore the previous workflow including setup steps and label, then start a new run. If a host update failed, pause starts and drain the host before restoring its saved configuration and compatible image digest.

## Before retiring an image

Notify owners of the affected labels, replacement, transition dates and rollback path. Check scheduled, manual, release, reusable and dynamically routed jobs, including rarely used branches. Obtain evidence for each replacement. Keep the old image available while any owner, test or queue check is outstanding.

After the announced window, confirm zero waiting and running jobs and no open reservations. Release removal separately as a breaking change. Preserve historical build tags, snapshots and pinned image references. The repository's `docs/profilmigration.md` contains the acceptance record and announcement template.
