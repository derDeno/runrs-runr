import contextlib
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from plan_build import affected, components, pending
from release_version import COMPONENTS, MAJOR, MINOR, PATCH, bump, main, severity


class VersionRules(unittest.TestCase):
    def test_levels(self):
        for message, level, result in [
            ("fix(ui): handle disconnects", PATCH, "1.2.4"),
            ("Adjust polling", PATCH, "1.2.4"),
            ("feat(agent): add profile", MINOR, "1.3.0"),
            ("feat!: change config", MAJOR, "2.0.0"),
            ("fix(agent)!: remove flag", MAJOR, "2.0.0"),
            ("feat: change API\n\nBREAKING CHANGE: new protocol", MAJOR, "2.0.0"),
        ]:
            with self.subTest(message=message):
                self.assertEqual(severity(message), level)
                self.assertEqual(bump("1.2.3", level), result)

    def test_ownership(self):
        for path, owners in [
            ("internal/webui/src/App.vue", {"controller"}),
            ("internal/host/controller.go", {"controller"}),
            ("internal/host/guest_identity.go", {"controller"}),
            ("internal/host/002_guest_identities.sql", {"controller"}),
            ("internal/bootstrap/identity.go", {"controller", "agent"}),
            ("internal/bootstrap/guest/guest.go", {"agent"}),
            ("internal/host/agent_guest_linux.go", {"agent"}),
            ("examples/runrs-runr-guest.service", {"agent"}),
            ("examples/runrs-grow-root.service", {"agent"}),
            ("examples/runrs-grow-root.sh", {"agent"}),
            ("internal/host/guest_protocol.go", {"agent", "controller"}),
            ("internal/scheduler/guest.go", {"controller"}),
            ("internal/provider/simulation/simulation.go", {"controller"}),
            ("internal/pool/clone.go", {"controller"}),
            ("cmd/agent/main.go", {"agent"}),
            ("internal/host/agent_darwin.go", {"agent"}),
            ("internal/host/sandbox_linux.go", {"agent"}),
            ("internal/host/docker_linux.go", {"agent"}),
            ("internal/host/protocol.go", {"controller", "agent"}),
            ("images/linux/general.Dockerfile", {"general"}),
            ("images/linux/entrypoint.sh", {"linux-runner-base", "general", "android"}),
            ("internal/host/runner_contract", set(COMPONENTS) - {"cache"}),
            ("internal/cache/store.go", {"cache"}),
            ("internal/cacheapi/types.go", {"controller", "cache"}),
            ("internal/webui/src/ui.test.ts", set()),
            ("internal/host/host_linux_test.go", set()),
            ("README.md", set()),
        ]:
            with self.subTest(path=path):
                self.assertEqual(components(path), owners)
        # A bundled agent requires a new image even at the same controller version.
        self.assertEqual(affected({"cmd/agent/main.go"}), ({"controller"}, {"agent"}, True))

    def test_recover_unpublished_version_after_revert(self):
        old = {"controller": "0.2.0", "agent": "0.1.1"}
        new = old | {"agent": "0.1.3"}
        with patch("plan_build.changes", return_value=set()), patch("plan_build.snapshot",
                side_effect=[("before", old), ("after", new)]):
            self.assertEqual(pending("before", "after"), ({"controller"}, {"agent"}, False))


class PushVersions(unittest.TestCase):
    script = Path(__file__).with_name("release_version.py").resolve()

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.repo = Path(tmp.name) / "work"
        self.repo.mkdir()
        self.git("init", "-q")
        self.git("config", "user.name", "Test")
        self.git("config", "user.email", "test@example.org")
        self.git("init", "--bare", "-q", "../remote.git")
        self.git("remote", "add", "origin", "../remote.git")
        self.start = self.commit("VERSION", "initial", "0.1.0")

    def git(self, *args):
        return subprocess.check_output(["git", *args], cwd=self.repo, encoding="utf-8").strip()

    def commit(self, file, message, content="example"):
        path = self.repo / file
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")
        self.git("add", file)
        self.git("commit", "-qm", message)
        return self.git("rev-parse", "HEAD")

    def push(self, before, event="push"):
        payload = self.repo.parent / "event.json"
        payload.write_text(json.dumps({"before": before}), encoding="utf-8")
        env = dict(os.environ, GITHUB_EVENT_PATH=str(payload), GITHUB_EVENT_NAME=event,
                   GITHUB_REF_NAME="dev", GITHUB_SHA=self.git("rev-parse", "HEAD"))
        output = subprocess.check_output([sys.executable, self.script, "--record"], cwd=self.repo,
                                         env=env, encoding="utf-8")
        values = dict(line.split("=", 1) for line in output.splitlines())
        versions = json.loads(values["versions"])
        self.assertEqual(values["release-tag"], f"runrs-runr-{versions['release']}-dev-g{env['GITHUB_SHA'][:12]}")
        return versions

    def test_cache_migration(self):
        old = self.commit("cmd/agent/main.go", "fix: agent")
        versions = self.push(self.start)
        self.assertNotIn("cache", versions)
        first = self.commit("cmd/runrs-runr-cache/main.go", "feat: cache")
        current = self.push(old)
        self.assertEqual(current, versions | {"cache": "0.1.0", "release": "0.2.0"})
        self.assertEqual(self.push(old), current)
        self.commit("internal/cache/store.go", "fix: store")
        self.assertEqual(self.push(first)["cache"], "0.1.1")
        self.assertEqual(affected({"internal/cache/store.go"}), ({"cache"}, set(), True))

    def test_pushes_and_retries(self):
        first = self.commit("internal/admin/server.go", "feat: add settings")
        initial = self.push(self.start)
        self.assertEqual(initial, dict.fromkeys(set(COMPONENTS) - {"cache"}, "0.1.0") | {"controller": "0.2.0", "release": "0.2.0"})
        self.assertEqual(self.push(self.start), initial)
        self.assertEqual(self.push(first, "workflow_dispatch"), initial)
        self.commit("cmd/agent/main.go", "fix: polling")
        self.commit("cmd/agent/other.go", "fix: timeout")
        second = self.commit("images/linux/android.Dockerfile", "feat(android)!: change SDK")
        updated = self.push(first)
        self.assertEqual(updated, initial | {"agent": "0.1.1", "android": "1.0.0", "release": "1.0.0"})
        self.commit("README.md", "feat!: docs")
        self.commit("docs/wiki/Linux-runner-migration.md", "docs: migration guide")
        self.commit("examples/host-agent.json", "docs: use Linux in the pilot")
        self.commit("examples/pilot-workflow.yml", "docs: verify pilot privileges")
        self.commit("internal/host/cache_test.go", "add tests")
        self.assertEqual(self.push(second), updated)
        self.assertEqual(self.git("tag").splitlines(), ["builds/v0.2.0", "builds/v1.0.0"])

    def test_reverted_feature_and_shared_fix(self):
        self.commit("internal/host/protocol.go", "feat: new protocol")
        self.git("revert", "--no-edit", "HEAD")
        self.commit("images/linux/Dockerfile", "fix: base image")
        result = self.push(self.start)
        self.assertEqual(result["controller"], "0.1.0")
        self.assertEqual(result["agent"], "0.1.0")
        for target in ("linux-runner-base", "android", "general"):
            self.assertEqual(result[target], "0.1.1")

    def test_stable_reuses_snapshot_after_merge(self):
        self.commit("cmd/agent/main.go", "feat(agent): add diagnostics")
        dev = self.commit("internal/cache/store.go", "feat: cache")
        versions = self.push(self.start)
        self.assertEqual(versions["cache"], "0.1.0")
        self.git("checkout", "-qb", "stable-test", self.start)
        self.git("merge", "--no-ff", "-qm", "Merge dev", dev)
        env = dict(GITHUB_REF_NAME="main", GITHUB_EVENT_NAME="workflow_dispatch",
                   GITHUB_SHA=self.git("rev-parse", "HEAD"), GITHUB_REPOSITORY="test/repo", GITHUB_RUN_ID="1")
        output = io.StringIO()
        with contextlib.chdir(self.repo), patch.dict(os.environ, env), patch.object(sys, "argv", [str(self.script)]), \
                patch("release_version.published_releases", return_value=[]), contextlib.redirect_stdout(output):
            main()
        values = dict(line.split("=", 1) for line in output.getvalue().splitlines())
        self.assertEqual(json.loads(values["versions"]), versions)
        self.assertEqual(values["release-tag"], "v0.2.0")
