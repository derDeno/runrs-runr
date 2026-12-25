"""Select dev builds from the last successful publication of each deliverable."""

import fnmatch
import json
import os
import re
import subprocess


IMAGES = {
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
    "cmd/runrs-runr-controller/", "cmd/hostctl/", "cmd/statectl/",
    "internal/webui/", "internal/admin/", "internal/control/", "internal/github/", "internal/scheduler/", "internal/state/",
)


def command(*args, timeout=30):
    return subprocess.check_output(args, encoding="utf-8", stderr=subprocess.PIPE, timeout=timeout).strip()


def published_image(image):
    try:
        index = json.loads(command("docker", "buildx", "imagetools", "inspect", image, "--format", "{{json .Manifest}}", timeout=15))
        return (index.get("annotations") or {}).get("org.opencontainers.image.revision")
    except (subprocess.SubprocessError, ValueError):
        return None


def published_native(repo, revision):
    endpoint = f"repos/{repo}/releases?per_page=100"
    try:
        pages = json.loads(command("gh", "api", "--paginate", "--slurp", endpoint))
    except (subprocess.SubprocessError, ValueError):
        return None, None
    candidates = {}
    for release in (release for page in pages for release in page):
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


def affected(paths):
    if paths is None:
        return set(IMAGES), set(NATIVE), True
    images, native, go_tests = set(), set(), False
    for path in paths:
        if path == "VERSION" or path.startswith((".github/workflows/", ".github/scripts/")):
            return set(IMAGES), set(NATIVE), True
        if path in ("docker-bake.hcl", ".dockerignore"):
            images.update(IMAGES)
        if path == "Dockerfile":
            images.add("controller")
        if path == "images/linux/general.Dockerfile":
            images.add("general")
        elif path == "images/linux/android.Dockerfile":
            images.add("android")
        elif path.startswith("images/linux/") or path == "internal/host/runner_contract":
            images.update(("linux-runner-base", "general", "android"))
        if path == "images/linux/fetch-actions-runner.sh":
            native.add("runner")
        if path.startswith(("cmd/", "internal/")) or path in ("go.mod", "go.sum"):
            go_tests = True
            if path.endswith("_test.go"):
                continue
            if path.startswith("internal/host/") and path.endswith("_darwin.go"):
                native.add("agent")
                continue
            images.add("controller")
            if path.startswith("cmd/agent/"):
                native.add("agent")
            elif path.startswith(CONTROLLER_ONLY):
                native.add("controller")
            else:
                native.update(("controller", "agent"))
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
        _, native, go_tests = affected(changes(base, revision))
        with open(os.environ["GITHUB_EVENT_PATH"], encoding="utf-8") as file:
            push = json.load(file)
        go_tests |= affected(changes(push.get("before"), revision))[2]
        images = set()
        for target, suffix in IMAGES.items():
            baseline = published_image(f"ghcr.io/{repo.lower()}{suffix}:dev")
            if target in affected(changes(baseline, revision))[0]:
                images.add(target)
    # Even an image-only controller rebuild needs a release at its exact tag
    # for host setup. The release reuses unchanged agent and runner archives.
    if "controller" in images and not native:
        native.add("controller")
    # A controller image contains native programs and keeps the Go test gate.
    go_tests |= "controller" in images or bool(native & {"controller", "agent"})
    for target in IMAGES:
        print(f"{target}={str(target in images).lower()}")
    print(f"native={json.dumps(sorted(native), separators=(',', ':'))}")
    print(f"go-tests={str(go_tests).lower()}")
    print(f"previous-native={previous or ''}")


if __name__ == "__main__":
    main()
