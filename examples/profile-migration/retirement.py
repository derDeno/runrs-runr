"""Read-only review of operator-supplied migration evidence. Never changes routing."""
import argparse
from datetime import datetime, timezone, timedelta
import json
from pathlib import Path
import re
import sys


STAGES = ("node", "setup", "docker", "android")
SHA = r"[0-9a-fA-F]{40}"
NAME = r"[a-z0-9][a-z0-9-]{0,47}"


def timestamp(value):
    if isinstance(value, str):
        try:
            result = datetime.fromisoformat(value.replace("Z", "+00:00"))
            if result.tzinfo is not None:
                return result
        except ValueError:
            pass
    return None


def review(record, now):
    issues = []

    def require(ok, message):
        if not ok:
            issues.append(message)

    def matches(value, pattern):
        return isinstance(value, str) and re.fullmatch(pattern, value) is not None

    def text(value):
        return isinstance(value, str) and value.strip().lower() not in ("", "offen", "pending", "unknown", "tbd")

    def positive(value):
        return type(value) is int and value > 0

    if not isinstance(record, dict) or type(record.get("version")) is not int or record["version"] != 1:
        return ["unsupported migration inventory"]
    for field in ("inventory_complete", "rare_jobs_verified", "all_teams_approved", "history_readable"):
        require(record.get(field) is True, field)
    announced, deadline, checked = (timestamp(record.get(k)) for k in ("announced_at", "deadline", "checked_at"))
    require(announced and deadline and checked and announced < deadline <= checked <= now,
            "announcement and elapsed deadline must precede the final check")
    require(checked and timedelta(0) <= now - checked <= timedelta(minutes=15), "repeat the final check within 15 minutes")
    for field in ("queued", "running", "open_reservations", "pending_cleanup", "unresolved_vms"):
        require(type(record.get(field)) is int and record[field] == 0, field + " must be zero")

    jobs = record.get("jobs")
    if not isinstance(jobs, list) or not jobs:
        return issues + ["missing jobs"]
    seen, routes, pools, approvals = set(), {}, {}, []
    for index, job in enumerate(jobs, 1):
        prefix = f"job {index}: "
        if not isinstance(job, dict):
            issues.append(prefix + "invalid entry")
            continue
        identity = ("repository", "workflow", "job", "trigger")
        for field in (*identity, "owner", "group", "rollback_config", "evidence"):
            require(text(job.get(field)), prefix + field)
        key = tuple(str(job.get(k)).strip() for k in identity)
        require(key not in seen, prefix + "duplicate job and trigger")
        seen.add(key)
        stage = job.get("stage")
        approved = timestamp(job.get("approved_at"))
        require(stage in STAGES, prefix + "stage")
        require(approved and checked and approved <= checked, prefix + "approval time")
        if stage in STAGES and approved:
            approvals.append((STAGES.index(stage), approved))
        old, label, pool = (job.get(k) for k in ("old_label", "label", "pool"))
        require(matches(old, NAME) and old.startswith("rr-") and not old.startswith("rr-vm-"), prefix + "legacy label")
        expected = {"rr-android": ("android",), "rr-linux-docker": ("docker",),
                    "rr-linux-setup": ("setup", "android")}
        if isinstance(old, str) and old in expected:
            require(stage in expected[old], prefix + "wrong migration stage for legacy profile")
        require(matches(label, NAME) and label.startswith("rr-vm-") and len(label) > 6, prefix + "distinct VM label")
        require(matches(pool, NAME) and positive(job.get("pool_revision")), prefix + "pool and revision")
        require(matches(job.get("template_revision"), SHA), prefix + "template digest")
        if isinstance(label, str) and isinstance(pool, str):
            route = (pool, job.get("pool_revision"), job.get("template_revision"), job.get("group"))
            require(routes.setdefault(label, route) == route and pools.setdefault(pool, label) == label,
                    prefix + "inconsistent pool routing")
        for field in ("baseline_commit", "candidate_commit", "rollback_commit"):
            require(matches(job.get(field), SHA), prefix + field)
        require(job.get("baseline_commit") == job.get("candidate_commit"), prefix + "compare the same commit")
        first, second = job.get("baseline_run"), job.get("candidate_run")
        require(positive(first) and positive(second) and first != second, prefix + "two distinct run IDs")
        require(matches(job.get("rollback_image"), r"sha256:[0-9a-f]{64}"), prefix + "rollback image digest")
        for flag in ("baseline_passed", "candidate_passed", "rollback_tested", "team_approved", "migrated"):
            require(job.get(flag) is True, prefix + flag)
        if stage == "android":
            for flag in ("sdk_approved", "resources_verified", "project_apk_verified"):
                require(job.get(flag) is True, prefix + flag)
            require(matches(job.get("package"), r"[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+"),
                    prefix + "APK package")
            for field in ("baseline_apk_sha256", "candidate_apk_sha256"):
                require(matches(job.get(field), r"[a-f0-9]{64}"), prefix + field)
    times = [at for _, at in sorted(approvals)]
    require(times == sorted(times), "approve node, setup, docker and Android in order")
    return issues


def unique_fields(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError(f"duplicate field {key}")
        result[key] = value
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("inventory", type=Path)
    args = parser.parse_args()
    try:
        record = json.loads(args.inventory.read_text(encoding="utf-8"), object_pairs_hook=unique_fields)
    except (OSError, ValueError) as err:
        print(err, file=sys.stderr)
        return 2
    issues = review(record, datetime.now(timezone.utc))
    if issues:
        print("KEEP existing execution paths")
        for issue in issues:
            print("-", issue)
        return 1
    print("Evidence complete for separate breaking release review. No changes made.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
