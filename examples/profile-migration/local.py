"""Exercise disposable job containers on a local Docker Engine without GitHub."""
import argparse
import json
from pathlib import Path
import secrets
import subprocess
import time

HERE = Path(__file__).resolve().parent
PROFILES = json.loads((HERE.parent / "linux-profiles-agent.json").read_text(encoding="utf-8"))["profiles"]
ENGINE = PROFILES["linux-docker"]["docker_image"]
CAPS = ["SETUID", "SETGID", "AUDIT_WRITE", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID"]
TARGETS = {"node": "linux", "setup": "linux-setup", "docker": "linux-docker"}

# Use the same Node release as the workflow, without relying on the General image.
PREPARE = """
work=$(mktemp -d)
cd "$work"
cp /fixtures/*.cjs /fixtures/.node-version /fixtures/package*.json .
if [ "$3" = node22 ]; then
  case "$(uname -m)" in
    x86_64) arch=x64; hash=9d942932535988091034dc94cc5f42b6dc8784d6366df3a36c4c9ccb3996f0c2 ;;
    aarch64) arch=arm64; hash=8cf30ff7250f9463b53c18f89c6c606dfda70378215b2c905d0a9a8b08bd45e0 ;;
    *) exit 2 ;;
  esac
  echo 22.14.0 > .node-version
  ext=gz
elif [ "$2" != docker ] && [ "$1" != rr-general ]; then
  ext=xz
  case "$(uname -m)" in
    x86_64) arch=x64; hash=bdebee276e58d0ef5448f3d5ac12c67daa963dd5e0a9bb621a53d1cefbc852fd ;;
    aarch64) arch=arm64; hash=a06d42807fb500f7459e5f3fa6cb431447352826ee6f07e14adfeec58a1b3210 ;;
    *) exit 2 ;;
  esac
fi
if [ -n "${ext:-}" ]; then
  version=$(cat .node-version)
  curl -fsSL --retry 2 "https://nodejs.org/dist/v$version/node-v$version-linux-$arch.tar.$ext" -o node.tar.$ext
  echo "$hash  node.tar.$ext" | sha256sum -c -
  tar xf node.tar.$ext
  export PATH="$work/node-v$version-linux-$arch/bin:$PATH"
fi
if [ "$3" = node22 ]; then
  npm install --package-lock-only --ignore-scripts --no-audit --no-fund --save-dev --save-exact playwright@1.52.0
fi
exec sh /fixtures/general.sh "$1" "$2"
"""


def docker(*args, **kwargs):
    return subprocess.run(["docker", *args], check=True, **kwargs)


def run(arch, profile, job, project):
    config = PROFILES[profile]
    image = f"runrs-runr-{'general' if profile == 'general' else 'linux'}:phase5-{arch}"
    name = "rr-probe-" + secrets.token_hex(8)
    engine = name + "-engine"
    socket = name + "-socket"
    use_engine = profile in ("general", "linux-docker")
    platform = "linux/" + arch
    limits = ["--cpus", str(config["cpus"]), "--memory", str(config["memory_bytes"])]
    args = ["run", "--rm", "--pull=never", "--platform", platform, "--name", name,
            "--entrypoint", "sh", "--cap-drop", "ALL", *limits,
            "--mount", f"type=bind,src={HERE},dst=/fixtures,readonly"]
    if profile == "linux":
        args += ["--security-opt", "no-new-privileges"]
    else:
        if profile != "general":
            args += ["--group-add", "rr-sudo"]
        for cap in CAPS:
            args += ["--cap-add", cap]
    print(f"Testing rr-{profile} / {job} on {arch}", flush=True)
    try:
        if use_engine:
            docker("volume", "create", socket, stdout=subprocess.DEVNULL)
            docker("run", "-d", "--pull=never", "--name", engine, "--privileged",
                   "--cgroupns=private", "--entrypoint", "dockerd", *limits,
                   "-v", socket + ":/rr-engine", ENGINE, "--host=unix:///rr-engine/docker.sock",
                   "--group=10001", "--storage-driver=overlay2", "--exec-opt=native.cgroupdriver=cgroupfs",
                   stdout=subprocess.DEVNULL)
            for _ in range(60):
                ready = subprocess.run(["docker", "exec", engine, "docker",
                                        "-H", "unix:///rr-engine/docker.sock", "info"],
                                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                if ready.returncode == 0:
                    break
                time.sleep(0.5)
            else:
                docker("logs", engine)
                raise RuntimeError("Private Docker daemon failed to start")
            args += ["-v", socket + ":/rr-engine", "-e", "DOCKER_HOST=unix:///rr-engine/docker.sock",
                     "--network", "container:" + engine]
        docker(*args, image, "-ec", PREPARE, "probe", "rr-" + profile, job, project, timeout=900)
        if profile == "linux-setup":
            docker("run", "--rm", "--pull=never", "--platform", platform, "--entrypoint", "sh",
                   "--cap-drop", "ALL", "--security-opt", "no-new-privileges", image,
                   "-ec", "! command -v tree && test ! -S /rr-engine/docker.sock && ! sudo -n true 2>/dev/null")
            print("PASS fresh Linux job after package installation", flush=True)
    finally:
        subprocess.run(["docker", "rm", "-fv", name], capture_output=True)
        if use_engine:
            subprocess.run(["docker", "rm", "-fv", engine], capture_output=True)
            docker("volume", "rm", socket, stdout=subprocess.DEVNULL)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--arch", required=True, choices=["amd64", "arm64"])
    parser.add_argument("--job", choices=list(TARGETS))
    parser.add_argument("--general", action="store_true", help="run the legacy profile instead")
    parser.add_argument("--project", choices=["node24", "node22"], default="node24")
    options = parser.parse_args()
    for selected in ([options.job] if options.job else TARGETS):
        run(options.arch, "general" if options.general else TARGETS[selected], selected, options.project)
