import json
import os
import re
import subprocess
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


def resolve(number, branch, revision):
    version_tuple(number)
    if branch == "main":
        return {"build": number, "image-tag": number, "release-tag": f"v{number}"}
    label = f"{number}-dev"
    suffix = f"g{revision[:12]}"
    return {
        "build": f"{label}+{suffix}",
        "image-tag": f"{label}-{suffix}",
        "release-tag": f"runrs-runr-{label}-{suffix}",
    }


def check_stable(version, versions, previous):
    if previous != version and versions and version <= max(versions):
        raise ValueError("This version is already released or superseded. Set the next version in VERSION on dev before merging to main.")


def main():
    env = os.environ
    revision = env["GITHUB_SHA"]
    branch = env["GITHUB_REF_NAME"]
    number = Path("VERSION").read_text(encoding="utf-8").strip()
    outputs = resolve(number, branch, revision)
    if branch == "main":
        marker = f'<!-- runrs-runr-release-run:{env["GITHUB_RUN_ID"]} -->'
        endpoint = f'repos/{env["GITHUB_REPOSITORY"]}/releases?per_page=100'
        pages = json.loads(subprocess.check_output(["gh", "api", "--paginate", "--slurp", endpoint], encoding="utf-8"))
        versions, previous = stable_history((release for page in pages for release in page), marker, revision)
        check_stable(version_tuple(number), versions, previous)
    for key, value in outputs.items():
        print(f"{key}={value}")


if __name__ == "__main__":
    try:
        main()
    except ValueError as error:
        raise SystemExit(str(error)) from error
