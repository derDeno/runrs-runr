"""Assign one independent SemVer per changed component on each dev push."""

import argparse
import json
import os
import re
import subprocess
from pathlib import Path

from plan_build import IMAGES, affected, changes, command, components, published_releases, snapshot

COMPONENTS = (*IMAGES, "agent")
PATCH, MINOR, MAJOR = 1, 2, 3


def version_tuple(text):
    if not re.fullmatch(r"(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)", text):
        raise ValueError(f"Expected a major.minor.patch version, got {text!r}")
    return tuple(map(int, text.split(".")))


def severity(message):
    subject = message.split("\n", 1)[0]
    if re.match(r"^\w+(?:\([^)]+\))?!:", subject) or re.search(r"^BREAKING[ -]CHANGE:", message, re.M):
        return MAJOR
    if re.match(r"^feat(?:\([^)]+\))?:", subject):
        return MINOR
    return PATCH


def bump(number, level):
    major, minor, patch = version_tuple(number)
    if level == MAJOR:
        return f"{major + 1}.0.0"
    if level == MINOR:
        return f"{major}.{minor + 1}.0"
    if level == PATCH:
        return f"{major}.{minor}.{patch + 1}"
    return number


def next_versions(previous, base, revision):
    paths = changes(base, revision)
    if paths is None:
        raise ValueError("Cannot determine changes from the previous build. Check the dev history.")
    images, native, _ = affected(paths)
    if not images and not native:
        return previous
    levels = {key: 0 for key in COMPONENTS}
    # Exclude reverted changes and keep feature/breaking markers local to
    # the files of their commit, including commits brought in by a merge.
    for commit in command("git", "rev-list", f"{base}..{revision}").splitlines():
        message = command("git", "show", "-s", "--format=%B", commit)
        level = severity(message)
        if level == PATCH:
            continue
        touched = command("git", "diff", "--no-renames", "--name-only", "-z", f"{commit}^1", commit)
        for path in paths.intersection(touched.split("\0")):
            for key in components(path):
                levels[key] = max(levels[key], level)
    for path in paths:
        for key in components(path):
            levels[key] = max(levels[key], PATCH)
    # A distribution groups native archives and may change independently
    # of the controller (for example on an agent-only push).
    levels["release"] = max(PATCH, *levels.values())
    versions = {key: bump(previous[key], level) for key, level in levels.items() if key in previous}
    if "cache" in images and "cache" not in previous:
        versions["cache"] = "0.1.0"
    return versions


def record(revision, versions):
    # Never move an existing tag or write a generated commit back to dev.
    tag = "builds/v" + versions["release"]
    subprocess.run(["git", "-c", "user.name=github-actions[bot]",
                    "-c", "user.email=41898282+github-actions[bot]@users.noreply.github.com",
                    "tag", "-a", tag, revision, "-m", json.dumps(versions, sort_keys=True)], check=True)
    subprocess.run(["git", "push", "--quiet", "origin", "refs/tags/" + tag], check=True)


def stable_history(releases, run_marker, revision):
    versions = set()
    previous = None
    for release in releases:
        tag = release["tag_name"]
        if release["draft"] or release["prerelease"] or not tag.startswith("v"):
            continue
        try:
            version = version_tuple(tag[1:])
        except ValueError:
            continue
        versions.add(version)
        if run_marker in (release.get("body") or ""):
            if previous is not None or release["target_commitish"] != revision:
                raise ValueError("The stable release for this run has inconsistent source metadata")
            previous = version
    return versions, previous


def check_stable(version, versions, previous):
    if previous != version and versions and version <= max(versions):
        raise ValueError("This distribution is already released or superseded. Merge a newer dev build.")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--record", action="store_true", help="publish a dev version snapshot")
    parser.add_argument("--check-stable", help="recheck the distribution before publication")
    args = parser.parse_args()
    env = os.environ
    revision = env["GITHUB_SHA"]
    branch = env["GITHUB_REF_NAME"]
    if args.check_stable:
        number = args.check_stable
    else:
        base, previous = snapshot(revision)
        if not base:
            if branch != "dev" or env["GITHUB_EVENT_NAME"] != "push":
                raise ValueError("Push to dev first and merge its tagged history into main.")
            base = json.loads(Path(env["GITHUB_EVENT_PATH"]).read_text(encoding="utf-8"))["before"]
            seed = Path("VERSION").read_text(encoding="utf-8").strip()
            previous = dict.fromkeys((*COMPONENTS, "release"), seed)
            previous.pop("cache")
        for value in previous.values():
            version_tuple(value)
        versions = next_versions(previous, base, revision)
        if versions != previous:
            if branch != "dev" or env["GITHUB_EVENT_NAME"] != "push":
                raise ValueError("Unversioned build changes. Push them to dev before publishing.")
            if args.record:
                record(revision, versions)
        number = versions["release"]
        tag = f"v{number}" if branch == "main" else f"runrs-runr-{number}-dev-g{revision[:12]}"
        print("versions=" + json.dumps(versions, separators=(",", ":")))
        print("release-tag=" + tag)
    if branch == "main":
        marker = f'<!-- runrs-runr-release-run:{env["GITHUB_RUN_ID"]} -->'
        versions, previous = stable_history(published_releases(env["GITHUB_REPOSITORY"]), marker, revision)
        check_stable(version_tuple(number), versions, previous)


if __name__ == "__main__":
    try:
        main()
    except ValueError as error:
        raise SystemExit(str(error)) from error
