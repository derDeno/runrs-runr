"""Select dev builds from the last successful publication of each deliverable."""

import fnmatch
import json
import os
import re
import subprocess
from functools import cache


IMAGES = {
    "cache": "-cache",
    "controller": "-controller",
    "linux-runner-base": "-linux",
    "general": "-general",
    "android": "-android",
}
NATIVE = {
    "controller": {"runrs-runr-controller-linux-amd64-dev.tar.gz", "runrs-runr-controller-linux-arm64-dev.tar.gz"},
    "agent": {"runrs-runr-agent-linux-amd64-dev.tar.gz", "runrs-runr-agent-linux-arm64-dev.tar.gz", "runrs-runr-agent-darwin-arm64-dev.tar.gz"},
    "runner": {"actions-runner-LICENSE.txt"},
}
SHA = re.compile(r"[a-f0-9]{40}")
CONTROLLER_ONLY = (
    "internal/host/guest_identity.go", "internal/host/002_guest_identities.sql",
    "cmd/runrs-runr-controller/", "cmd/hostctl/", "cmd/statectl/",
    "internal/provider/", "internal/pool/",
    "internal/webui/", "internal/admin/", "internal/control/", "internal/github/", "internal/scheduler/", "internal/state/",
    "internal/host/controller.go", "internal/host/hosts.sql", "internal/host/managed_pki.go",
    "internal/simulation/controller.go",
)
AGENT_ONLY = (
    "internal/bootstrap/guest/", "examples/runrs-runr-guest.service",
    "examples/runrs-grow-root.service", "examples/runrs-grow-root.sh",
    "cmd/agent/", "internal/simulation/agent.go", "internal/host/agent_",
    "internal/host/budget_linux.go", "internal/host/cache.go", "internal/host/docker_linux.go",
    "internal/host/native_unix.go", "internal/host/update_unix.go",
    "internal/host/sandbox_linux.go", "internal/host/tasks.sql", "internal/host/002_profile_cache.sql",
)


def command(*args, timeout=30):
    return subprocess.check_output(args, encoding="utf-8", stderr=subprocess.PIPE, timeout=timeout).strip()


@cache
def snapshot(revision):
    tags = command("git", "tag", "--merged", revision, "--list", "builds/v*", "--sort=-version:refname")
    if not tags:
        return None, {}
    tag = tags.splitlines()[0]
    versions = json.loads(command("git", "tag", "--list", tag, "--format=%(contents)"))
    expected = {*IMAGES, "agent", "release"}
    if set(versions) not in (expected, expected - {"cache"}) or tag != "builds/v" + versions["release"]:
        raise ValueError(f"Invalid component snapshot in {tag}")
    return command("git", "rev-parse", f"{tag}^{{commit}}"), versions


def published_image(image):
    try:
        index = json.loads(command("docker", "buildx", "imagetools", "inspect", image, "--format", "{{json .Manifest}}", timeout=15))
        return (index.get("annotations") or {}).get("org.opencontainers.image.revision")
    except (subprocess.SubprocessError, ValueError):
        return None


def published_releases(repo):
    endpoint = f"repos/{repo}/releases?per_page=100"
    pages = json.loads(command("gh", "api", "--paginate", "--slurp", endpoint))
    return (release for page in pages for release in page)


def published_native(repo, revision):
    try:
        releases = published_releases(repo)
    except (subprocess.SubprocessError, ValueError):
        return None, None
    candidates = {}
    for release in releases:
        tag = release["tag_name"]
        if release["draft"] or not release["prerelease"] or not tag.startswith("runrs-runr-"):
            continue
        base = release["target_commitish"]
        if not SHA.fullmatch(base) or base in candidates:
            continue
        files = {item["name"] for item in release["assets"]}
        if not set.union(*NATIVE.values()) <= files:
            continue
        if not all(any(fnmatch.fnmatch(path, f"actions-runner-{platform}-*.tar.gz") for path in files)
                   for platform in ("linux-x64", "linux-arm64", "osx-arm64")):
            continue
        candidates[base] = tag
    # The release list's date order can differ from Git ancestry. Prefer a
    # published descendant over an older commit even when it is listed later.
    if candidates:
        for base in command("git", "rev-list", "--topo-order", revision).splitlines():
            if base in candidates:
                return candidates[base], base
    return None, None


def ancestor(base, revision):
    return subprocess.run(["git", "merge-base", "--is-ancestor", base, revision], check=False, capture_output=True).returncode == 0


def changes(base, revision):
    if not base or not SHA.fullmatch(base) or not ancestor(base, revision):
        return None
    result = command("git", "-c", "core.quotepath=false", "diff", "--name-only", "--no-renames", "-z", base, revision)
    return set(filter(None, result.split("\0")))


def components(path):
    """Version owners, independent of which packages need rebuilding."""
    if path.endswith(("_test.go", ".test.ts", ".spec.ts", ".md")) or "/testdata/" in path:
        return set()
    if path in ("Dockerfile", ".dockerignore") or path.startswith(CONTROLLER_ONLY):
        return {"controller"}
    if path.startswith(("cmd/runrs-runr-cache/", "internal/cache/")):
        return {"cache"}
    if path.startswith("internal/cacheapi/"):
        return {"cache", "controller"}
    if path in ("go.mod", "go.sum") or path.startswith("internal/buildinfo/"):
        return {"controller", "agent", "cache"}
    if path.startswith(AGENT_ONLY):
        return {"agent"}
    if path == "images/linux/general.Dockerfile":
        return {"general"}
    if path == "images/linux/android.Dockerfile":
        return {"android"}
    if path.startswith("images/linux/"):
        return {"linux-runner-base", "general", "android"}
    if path in ("internal/host/runner_contract", "VERSION"):
        return (set(IMAGES) - {"cache"}) | {"agent"}
    if path == "docker-bake.hcl":
        return set(IMAGES)
    if path.startswith(("cmd/", "internal/")) or path in ("go.mod", "go.sum"):
        return {"controller", "agent"}
    return set()


def affected(paths):
    if paths is None:
        return set(IMAGES), set(NATIVE), True
    images, native, go_tests = set(), set(), False
    for path in paths:
        if path.startswith(".github/scripts/test_"):
            continue
        if path == "VERSION" or path.startswith((".github/workflows/", ".github/scripts/")):
            return set(IMAGES), set(NATIVE), True
        owners = components(path)
        images.update(owners.intersection(IMAGES))
        # The controller image includes the agent. Its release also supplies
        # the macOS runner and agent downloads for host setup.
        if "agent" in owners or path == "images/linux/fetch-actions-runner.sh":
            images.add("controller")
        if path == "images/linux/fetch-actions-runner.sh":
            native.add("runner")
        if path.startswith(("cmd/", "internal/")) or path in ("go.mod", "go.sum"):
            go_tests = True
            native.update(owners & {"controller", "agent"})
    return images, native, go_tests


def pending(base, revision):
    paths = changes(base, revision)
    images, native, go_tests = affected(paths)
    if paths is not None:
        # A failed publication followed by a revert can have an empty source
        # diff but a newer assigned version. Never reuse a stale archive.
        _, published = snapshot(base)
        _, current = snapshot(revision)
        for key in (*IMAGES, "agent"):
            if published.get(key) != current.get(key):
                images.add("controller" if key == "agent" else key)
                if key in ("controller", "agent"):
                    native.add(key)
    return images, native, go_tests


def main():
    revision = os.environ["GITHUB_SHA"]
    repo = os.environ["GITHUB_REPOSITORY"]
    event = os.environ["GITHUB_EVENT_NAME"]
    branch = os.environ["GITHUB_REF_NAME"]
    if branch == "main" or event != "push":
        images, native, go_tests = affected(None)
        previous = ""
    else:
        previous, base = published_native(repo, revision)
        _, native, go_tests = pending(base, revision)
        with open(os.environ["GITHUB_EVENT_PATH"], encoding="utf-8") as file:
            push = json.load(file)
        go_tests |= affected(changes(push.get("before"), revision))[2]
        images = set()
        for target, suffix in IMAGES.items():
            baseline = published_image(f"ghcr.io/{repo.lower()}{suffix}:dev")
            if target in pending(baseline, revision)[0]:
                images.add(target)
    # Each controller embeds the exact release that supplies its downloads.
    if "controller" in images or native:
        native.add("controller")
    # A controller image contains native programs and keeps the Go test gate.
    go_tests |= "cache" in images or "controller" in images or bool(native & {"controller", "agent"})
    for target in IMAGES:
        print(f"{target}={str(target in images).lower()}")
    print(f"native={json.dumps(sorted(native), separators=(',', ':'))}")
    print(f"go-tests={str(go_tests).lower()}")
    print(f"previous-native={previous or ''}")


if __name__ == "__main__":
    main()
