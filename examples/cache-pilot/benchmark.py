"""Opt-in public download probes for Docker or a single fresh native guest."""
import argparse
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile
import time
from urllib.parse import urlsplit

HERE = Path(__file__).resolve().parent
IMAGES = {"playwright": "node:22-bookworm-slim", "npm": "node:22-bookworm-slim", "apt": "ubuntu:24.04",
          "pypi": "python:3.13-slim", "node": "golang:1.26"}
ORIGIN = "https://mirror:8443"


def docker(*args, **kwargs):
    return subprocess.check_output(["docker", *args], text=True, timeout=600, **kwargs)


def native_probe(options):
    """Measure one fresh native runner without touching the management API."""
    env = {key: os.environ[key] for key in ("HOME", "PATH", "NODE_EXTRA_CA_CERTS") if key in os.environ}
    mirror = os.environ.get("PLAYWRIGHT_DOWNLOAD_HOST", "")
    if bool(mirror) != (options.native_mode in ("cold", "warm")):
        raise ValueError("Selected measurement does not match the guest's Playwright configuration")
    if mirror:
        url = urlsplit(mirror)
        if (url.scheme != "https" or not url.hostname or url.username is not None
                or mirror != "https://" + url.netloc + "/playwright"):
            raise ValueError("Expected the public Playwright endpoint without credentials")
        env["RUNRS_CACHE_ORIGIN"] = "https://" + url.netloc
    start = time.monotonic()
    result = subprocess.run(["sh", str(HERE / "probe.sh"), "playwright"], env=env,
                            stdout=subprocess.DEVNULL, timeout=600, check=False)
    print(json.dumps(dict(source="playwright", arch=options.arch, mode=options.native_mode,
                          guest_id=os.environ["RUNNER_NAME"], guest_revision=options.guest_revision,
                          pool_revision=options.pool_revision, mirror=bool(mirror),
                          probe_seconds=round(time.monotonic() - start, 3), exit_code=result.returncode)))
    result.check_returncode()


def benchmark(root, network, source, arch, image, guest_revision=None, pool_revision=None):
    name = network + "-cache"
    env = dict(os.environ, RUNRS_CACHE_TOKEN=secrets.token_hex(32),
               RUNRS_CACHE_ORIGIN=ORIGIN, RUNRS_CACHE_CATALOG=json.dumps({} if source == "playwright" else {source: catalog[source]}))
    docker("run", "-d", "--rm", "--network", network, "--network-alias", "mirror",
           "--name", name, "-e", "RUNRS_CACHE_TOKEN", "-e", "RUNRS_CACHE_ORIGIN",
           "-e", "RUNRS_CACHE_CATALOG", "-v", f"{root}/tls:/tls:ro", image, env=env)

    def counters():
        raw = docker("run", "--rm", "--network", network, "-v", f"{root}/tls/tls.crt:/ca:ro",
                     "-e", "RUNRS_CACHE_TOKEN", "golang:1.26", "sh", "-ec",
                     'curl --retry 5 --retry-connrefused --cacert /ca -fsS '
                     '-H "Authorization: Bearer $RUNRS_CACHE_TOKEN" '
                     f'-H "X-Runrs-Cache-Source: {source}" https://mirror:9443/v1/status', env=env)
        return json.loads(raw)

    try:
        before = counters()
        client = IMAGES[source]
        # Pull before starting the timer.
        docker("run", "--platform", "linux/" + arch, "--rm", client, "true")
        for mode in ("direct", "cold", "warm"):
            cert = "public.crt" if mode == "direct" else "tls/tls.crt"
            endpoint = "" if mode == "direct" else ORIGIN
            client_id = network + "-" + source + "-" + mode
            start = time.monotonic()
            output = docker("run", "--rm", "--name", client_id, "--platform", "linux/" + arch, "--network", network,
                            "-v", f"{root}/{cert}:/ca:ro", "-v", f"{HERE}/probe.sh:/probe:ro",
                            "-e", "PILOT_CA=/ca", "-e", "RUNRS_CACHE_ORIGIN=" + endpoint,
                            client, "sh", "-ec", 'sh /probe "$1" >&2; cat /sys/class/net/eth0/statistics/rx_bytes',
                            "probe", source)
            elapsed = time.monotonic() - start
            after = counters()
            delta = {key: after[key] - before[key] for key in ("External", "Hits", "Misses", "Failed")}
            print(json.dumps(dict(source=source, arch=arch, mode=mode, seconds=round(elapsed, 3),
                                  client_id=client_id, guest_revision=guest_revision,
                                  pool_revision=pool_revision, client_rx=int(output), **delta)), flush=True)
            if mode == "warm" and source == "playwright" and (delta["External"] or delta["Hits"] < 2):
                raise RuntimeError("Browser downloads did not reuse the central cache")
            if delta["Failed"] or (mode == "warm" and not delta["Hits"]) or (mode == "cold" and not delta["External"]):
                raise RuntimeError(f"Unexpected cache result for {source} {mode}")
            before = after
    finally:
        docker("logs", name)
        docker("rm", "-f", name)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--arch", choices=["arm64", "amd64"], required=True)
    parser.add_argument("--image", default="runrs-runr-cache:local")
    parser.add_argument("--source", choices=list(IMAGES))
    parser.add_argument("--guest-revision", help="Guest image or template revision")
    parser.add_argument("--pool-revision", type=int, help="Positive pool revision number")
    parser.add_argument("--native-mode", choices=["direct", "cold", "warm", "fallback"],
                        help="Measure the current ephemeral Playwright runner instead of Docker clients")
    options = parser.parse_args()
    if options.pool_revision is not None and options.pool_revision < 1:
        parser.error("Expected a positive pool revision")
    if options.native_mode:
        if (not options.guest_revision or not options.pool_revision or not os.getenv("RUNNER_NAME")
                or options.source not in (None, "playwright")):
            parser.error("Native Playwright probes need RUNNER_NAME and both revisions")
        native_probe(options)
        raise SystemExit(0)
    catalog = json.loads((HERE / "catalog.json").read_text(encoding="utf-8"))
    net = "runrs-pilot-" + secrets.token_hex(6)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        tls = root / "tls"
        tls.mkdir()
        subprocess.run(["openssl", "req", "-x509", "-nodes", "-newkey", "rsa:2048",
                        "-subj", "/CN=mirror", "-addext", "subjectAltName=DNS:mirror",
                        "-days", "1", "-keyout", tls / "tls.key", "-out", tls / "tls.crt"],
                       check=True, stderr=subprocess.DEVNULL)
        # Disposable fixture under a private temporary directory, read by UID 65532.
        (tls / "tls.key").chmod(0o644)
        (root / "public.crt").write_text(docker("run", "--rm", "golang:1.26", "cat",
                                                "/etc/ssl/certs/ca-certificates.crt"), encoding="utf-8")
        docker("network", "create", net)
        try:
            for source in [options.source] if options.source else IMAGES:
                benchmark(root, net, source, options.arch, options.image,
                          options.guest_revision, options.pool_revision)
        finally:
            docker("network", "rm", net)
