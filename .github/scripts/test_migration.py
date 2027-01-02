import json
from datetime import datetime, timezone
from pathlib import Path
import runpy
import unittest
from unittest.mock import patch

import plan_build


EXAMPLES = Path(__file__).resolve().parents[2] / "examples"
PILOT = EXAMPLES / "profile-migration"
CHECK = runpy.run_path(str(PILOT / "retirement.py"))
NOW = datetime(2026, 12, 1, 12, tzinfo=timezone.utc)


def inventory():
    return json.loads((PILOT / "inventory.json").read_text(encoding="utf-8"))


def accepted():
    data = inventory()
    data.update(inventory_complete=True, rare_jobs_verified=True, all_teams_approved=True,
                history_readable=True, announced_at="2026-10-01T10:00:00Z",
                deadline="2026-12-01T10:00:00Z", checked_at="2026-12-01T11:59:00Z",
                queued=0, running=0, open_reservations=0, pending_cleanup=0, unresolved_vms=0)
    for i, job in enumerate(data["jobs"]):
        job.update(repository="org/project", owner="team", pool_revision=1, template_revision="a"*40,
                   baseline_commit="b"*40, candidate_commit="b"*40, baseline_run=10+i, candidate_run=20+i,
                   baseline_passed=True, candidate_passed=True, evidence="project test report",
                   rollback_commit="c"*40, rollback_config="config-v1", rollback_image="sha256:"+"d"*64,
                   rollback_tested=True, team_approved=True, approved_at=f"2026-11-0{i+1}T10:00:00Z", migrated=True)
    data["jobs"][-1].update(sdk_approved=True, resources_verified=True, project_apk_verified=True,
                            package="org.project", baseline_apk_sha256="a"*64, candidate_apk_sha256="b"*64)
    return data


class MigrationTest(unittest.TestCase):
    def test_historical_snapshots_with_both_runner_images(self):
        for cache in (False, True):
            versions = dict.fromkeys(("release", "controller", "agent", "linux-runner-base", "general", "android"), "0.2.0")
            if cache:
                versions["cache"] = "0.1.0"
            with patch("plan_build.command", side_effect=["builds/v0.2.0", json.dumps(versions), "abc"]):
                self.assertEqual(plan_build.snapshot(f"fixture-{cache}"), ("abc", versions))
        plan_build.snapshot.cache_clear()

    def test_pilot_routes(self):
        workflow = (EXAMPLES / "pilot-vm-migration.yml").read_text(encoding="utf-8")
        self.assertIn("workflow_dispatch:", workflow)
        self.assertNotIn("push:", workflow)
        self.assertTrue(CHECK["review"](inventory(), NOW))
        for job in inventory()["jobs"]:
            self.assertIn(f'"{job["stage"]}":"{job["label"]}"', workflow)
        self.assertEqual(CHECK["review"](accepted(), NOW), [])

    def test_unknown_busy_or_stale_blocks_retirement(self):
        for field in ("queued", "running", "open_reservations", "pending_cleanup", "unresolved_vms"):
            for value in (1, None, False, "0"):
                self.assertTrue(CHECK["review"]({**accepted(), field: value}, NOW), field)
        for field, value in (("jobs", []), ("rare_jobs_verified", False), ("inventory_complete", False),
                             ("all_teams_approved", False), ("history_readable", False),
                             ("checked_at", "2026-12-01T11:44:00Z"), ("checked_at", "2026-12-01T12:01:00Z"),
                             ("deadline", "2026-12-01T12:00:00Z"), ("announced_at", "2026-10-01")):
            self.assertTrue(CHECK["review"]({**accepted(), field: value}, NOW), field)
        with self.assertRaises(ValueError):
            json.loads('{"queued": 3, "queued": 0}', object_pairs_hook=CHECK["unique_fields"])

    def test_each_job_requires_comparable_runs_and_rollback(self):
        for field, value in (("label", "rr-general"), ("pool", "linux-medium"), ("pool_revision", False),
                             ("template_revision", ""), ("candidate_commit", "f"*40), ("candidate_run", 13),
                             ("stage", "node"), ("approved_at", "2026-11-01T09:00:00Z"),
                             ("team_approved", False), ("rollback_tested", False), ("rollback_image", ""),
                             ("candidate_passed", False), ("sdk_approved", False), ("resources_verified", False),
                             ("project_apk_verified", False), ("candidate_apk_sha256", ""), ("package", "")):
            data = accepted()
            data["jobs"][-1][field] = value
            self.assertTrue(CHECK["review"](data, NOW), field)
