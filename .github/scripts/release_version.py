import json
import os
import re
import subprocess
import sys
from pathlib import Path


def version_tuple(text):
    if not re.fullmatch(r"(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)", text):
        raise ValueError(f"Expected a major.minor.patch version, got {text!r}")
    return tuple(map(int, text.split(".")))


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


def next_version(base, bump):
    major, minor, patch = base
    match bump:
        case "major":
            return major + 1, 0, 0
        case "minor":
            return major, minor + 1, 0
        case "patch":
            return major, minor, patch + 1
        case _:
            raise ValueError("Select major, minor, or patch when dispatching a release on main")


def resolve(seed, versions, previous, branch, bump, revision):
    base = max(versions, default=seed)
    if branch == "dev":
        if bump != "none":
            raise ValueError("Select none for a development build")
        version = base
    else:
        version = previous if previous is not None else next_version(base, bump)
    number = ".".join(map(str, version))
    label = f"{number}-dev" if branch == "dev" else number
    suffix = f"g{revision[:12]}"
    return {
        "build": f"{label}+{suffix}",
        "image-tag": f"{label}-{suffix}",
        "release-tag": f"runrs-runr-{label}-{suffix}" if branch == "dev" else f"v{number}",
        "stable-version": number if branch == "main" else "",
    }


def already_published(version, versions, previous):
    if version == previous:
        return True
    if versions and version <= max(versions):
        raise ValueError("The selected version has been superseded. Run the workflow again on main to choose a new version.")
    return False


def main(args):
    env = os.environ
    revision = env["GITHUB_SHA"]
    marker = f'<!-- runrs-runr-release-run:{env["GITHUB_RUN_ID"]} -->'
    endpoint = f'repos/{env["GITHUB_REPOSITORY"]}/releases?per_page=100'
    pages = json.loads(subprocess.check_output(["gh", "api", "--paginate", "--slurp", endpoint], encoding="utf-8"))
    versions, previous = stable_history((release for page in pages for release in page), marker, revision)
    if args[0] == "check":
        print(f"already-published={str(already_published(version_tuple(args[1]), versions, previous)).lower()}")
        return
    seed = version_tuple(Path("VERSION").read_text(encoding="utf-8").strip())
    outputs = resolve(seed, versions, previous, env["GITHUB_REF_NAME"], env.get("RELEASE_BUMP") or "none", revision)
    for key, value in outputs.items():
        print(f"{key}={value}")


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except ValueError as error:
        raise SystemExit(str(error)) from error
