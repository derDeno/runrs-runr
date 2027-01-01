package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRunnerSecurityArgs(t *testing.T) {
	for _, kind := range []string{"", "android", "general"} {
		for _, sudo := range []bool{false, true} {
			args := runnerSecurityArgs(Profile{CacheKind: kind}, RunnerBuild{sudo: sudo})
			if kind == "general" && sudo {
				if !slices.Contains(args, "SETUID") || !slices.Contains(args, "SETGID") ||
					slices.Contains(args, "no-new-privileges") || slices.Contains(args, "--privileged") {
					t.Fatalf("unexpected General sudo settings: %v", args)
				}
			} else if !slices.Equal(args, []string{"--cap-drop", "ALL", "--security-opt", "no-new-privileges"}) {
				t.Fatalf("unexpected permissions for cache kind %q, sudo=%v: %v", kind, sudo, args)
			}
		}
	}
}

func generalFixture(t *testing.T) (context.Context, docker, Profile) {
	t.Helper()
	image, data := os.Getenv("RUNRS_RUNR_TEST_GENERAL"), os.Getenv("RUNRS_RUNR_TEST_DATA")
	if image == "" || data == "" {
		t.Skip("set RUNRS_RUNR_TEST_GENERAL and RUNRS_RUNR_TEST_DATA on a Linux Docker host")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	t.Cleanup(cancel)
	d := docker{socket: "/var/run/docker.sock", host: fmt.Sprintf("test-%x", randBytes()[:6]), data: data}
	return ctx, d, Profile{Image: image, CPUs: 1, MemoryBytes: 1 << 30, MinFreeBytes: 512 << 20,
		CacheKind: "general", CacheVersion: "offline-smoke", DockerImage: DefaultDockerImage}
}

func startGeneralRunner(t *testing.T, ctx context.Context, d docker, p Profile, id string, install int64) (container, Profile) {
	t.Helper()
	return startLinuxRunner(t, ctx, d, p, id, install, "general")
}

func startLinuxRunner(t *testing.T, ctx context.Context, d docker, p Profile, id string, install int64, profile string) (container, Profile) {
	t.Helper()
	if p.NeedsStorage() {
		p.sandbox = cacheKey(Assignment{ID: id, InstallationID: install, Profile: profile}, p)
	}
	t.Cleanup(func() {
		recovery, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if item, err := d.Inspect(recovery, id); err == nil && item.State == "running" {
			_ = d.Stop(recovery, item)
		}
		_ = d.Clean(recovery, id)
		if p.sandbox != "" {
			_ = d.evictCache(recovery, p.sandbox)
		}
	})
	item, err := d.Create(ctx, id, p)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := d.command(ctx, "container", "start", item.ID).CombinedOutput(); err != nil {
		t.Fatalf("start managed fixture: %v: %s", err, out)
	}
	return item, p
}

func TestUniversalLinuxProfiles(t *testing.T) {
	image, data := os.Getenv("RUNRS_RUNR_TEST_UNIVERSAL"), os.Getenv("RUNRS_RUNR_TEST_DATA")
	if image == "" || data == "" {
		t.Skip("set RUNRS_RUNR_TEST_UNIVERSAL and RUNRS_RUNR_TEST_DATA on a Linux Docker host")
	}
	d := docker{socket: "/var/run/docker.sock", host: fmt.Sprintf("test-%x", randBytes()[:6]), data: data}
	for _, name := range []string{"linux-setup", "linux", "linux-docker"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			p := Profile{Image: image, CPUs: 1, MemoryBytes: 1 << 30, MinFreeBytes: 1}
			if name != "linux" {
				p.RequireUniversal, p.CacheVersion = true, "linux-v1"
				p.Execution = &LinuxExecution{Sudo: true, Docker: name == "linux-docker", Caches: PackageCaches{NPM: true, Pip: true}}
			}
			if name == "linux-docker" {
				p.DockerImage = DefaultDockerImage
			}
			job, _ := startLinuxRunner(t, ctx, d, p, name, 10, name)
			out, err := d.command(ctx, "container", "exec", job.ID, "sh", "-ec", `
				test "$(id -u)" = 10001
				test -w "$AGENT_TOOLSDIRECTORY"
				test ! -e "$AGENT_TOOLSDIRECTORY/previous-job"
				touch "$AGENT_TOOLSDIRECTORY/previous-job"
				test ! -x /usr/bin/hello
				if [ "$1" = linux ]; then
					if sudo -n true; then exit 1; fi
				else
					test "$(sudo -n id -u)" = 0
					test "$npm_config_cache" = /rr-cache/npm
					test "$PIP_CACHE_DIR" = /rr-cache/pip
				fi
				if [ "$1" = linux-docker ]; then
					test /var/run/docker.sock -ef /rr-engine/docker.sock
					docker info >/dev/null
					docker buildx version
					docker compose version
				else
					test ! -S /var/run/docker.sock
					test -z "$DOCKER_HOST"
				fi
				if [ "$1" = linux-setup ]; then
					sudo -n apt-get update
					sudo -n apt-get install -y --no-install-recommends hello
					hello
				fi
			`, "profile", name).CombinedOutput()
			if err != nil {
				t.Fatalf("profile check failed: %v: %s", err, out)
			}
		})
	}
}

func TestManagedGeneralIndependentCapabilities(t *testing.T) {
	ctx, d, p := generalFixture(t)
	p.CacheKind, p.DockerImage = "", ""
	p.Execution = &LinuxExecution{Sudo: true, Caches: PackageCaches{Pip: true, Gradle: true}}
	setup, scoped := startGeneralRunner(t, ctx, d, p, "setup-only", 10)
	if out, err := d.command(ctx, "container", "exec", setup.ID, "sh", "-ec", `
		test "$(sudo -n id -u)" = 0
		test "$PIP_CACHE_DIR" = /rr-cache/pip
		test -z "$npm_config_cache$DOCKER_HOST"
		test ! -S /var/run/docker.sock
		sudo -n mkdir -m 700 "$GRADLE_USER_HOME/root-owned"
		sudo -n touch "$GRADLE_USER_HOME/root-owned/file"
	`).CombinedOutput(); err != nil {
		t.Fatalf("sudo and pip without Docker: %v: %s", err, out)
	}
	if err := d.Stop(ctx, setup); err != nil {
		t.Fatal(err)
	}
	if err := d.Clean(ctx, "setup-only"); err != nil {
		t.Fatal(err)
	}
	packages := filepath.Join(d.data, "caches", scoped.sandbox, "packages")
	if _, err := os.Stat(filepath.Join(packages, "job-homes", "setup-only")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("job home survived cleanup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(packages, "gradle", "caches")); err != nil {
		t.Fatalf("cleanup removed the persistent Gradle cache: %v", err)
	}
	p.Execution = &LinuxExecution{Docker: true}
	p.DockerImage = DefaultDockerImage
	engine, _ := startGeneralRunner(t, ctx, d, p, "docker-only", 20)
	if out, err := d.command(ctx, "container", "exec", engine.ID, "sh", "-ec", `
		if sudo -n true 2>/dev/null; then exit 1; fi
		test ! -d /rr-cache
		test -z "$npm_config_cache$PIP_CACHE_DIR"
		docker info >/dev/null
	`).CombinedOutput(); err != nil {
		t.Fatalf("Docker without sudo or package caches: %v: %s", err, out)
	}
}

func TestManagedGeneralAPT(t *testing.T) {
	ctx, d, profile := generalFixture(t)
	const id = "apt-test"
	item, _ := startGeneralRunner(t, ctx, d, profile, id, 10)
	if out, err := d.command(ctx, "container", "exec", item.ID, "sh", "-ec", `
		umask 077
		test "$(id -u)" = 10001
		test "$(sudo -n id -u)" = 0
		test -S /var/run/docker.sock
		sudo -n apt-get update
		sudo -n apt-get install -y --no-install-recommends hello
		hello
		sudo -n mkdir -m 700 /runner/_work/root-owned
		sudo -n touch /runner/_work/root-owned/file
	`).CombinedOutput(); err != nil {
		t.Fatalf("run package commands: %v: %s", err, out)
	}
	if err := d.Stop(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := d.Clean(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d.data, "workspaces", id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("workspace remains after cleanup: %v", err)
	}
}

func TestManagedGeneralDockerLifecycle(t *testing.T) {
	ctx, d, profile := generalFixture(t)
	profile.CPUs, profile.MemoryBytes = 2, 3<<30
	run := func(r container, body string) string {
		t.Helper()
		data, err := d.command(ctx, "container", "exec", r.ID, "sh", "-ec", body).CombinedOutput()
		if err != nil {
			t.Fatalf("run managed fixture: %v: %s", err, data)
		}
		return strings.TrimSpace(string(data))
	}
	first, firstProfile := startGeneralRunner(t, ctx, d, profile, "first", 10)
	inner, err := d.inspect(ctx, "first", d.name("first")+"-engine")
	if err != nil {
		t.Fatal(err)
	}
	loadFixtureImages(t, ctx, d, inner)
	if first.cgroupParent == "" || first.cgroupParent != inner.cgroupParent {
		t.Fatal("runner and private daemon must share a parent cgroup")
	}
	// Match setup-buildx-action's default driver without passing an explicit endpoint.
	run(first, `
		test "$DOCKER_HOST" = unix:///rr-engine/docker.sock
		test -S /rr-engine/docker.sock
		test /var/run/docker.sock -ef /rr-engine/docker.sock
		test "$RUNRS_RUNR_CPUS" = 2
		unset DOCKER_HOST
		docker buildx create --name fixture --driver docker-container --use
		docker buildx rm fixture
	`)
	t.Log(run(first, `
		cd /runner/_work
		printf 'checkout\n' > checkout-marker
		mkdir -p main/project main/dependency
		printf 'dependency\n' > main/dependency/marker
		printf 'FROM scratch\nCOPY checkout-marker /marker\n' >Dockerfile
		cat >compose.yaml <<'YAML'
services:
  db:
    image: postgres:16-alpine
    environment:
      POSTGRES_PASSWORD: local-fixture
    ports:
      - "127.0.0.1:5432:5432"
    healthcheck:
      test: ["CMD", "pg_isready", "-U", "postgres"]
      interval: 1s
      timeout: 1s
      retries: 15
YAML
		docker compose up --wait
		python3 -c 'import socket; socket.create_connection(("127.0.0.1",5432), 5).close()'
		docker run --rm --entrypoint sh -v /runner/_work:/check:ro postgres:16-alpine -ec 'test -f /check/checkout-marker'
		cd /runner/_work/main/project
		docker run --rm --entrypoint sh -v "$PWD/..:/runner/_work/main:ro" postgres:16-alpine -ec 'test -f /runner/_work/main/dependency/marker'
		cd /runner/_work
		docker run -d --name test-registry -p 127.0.0.1:5000:5000 registry:3
		for i in 1 2 3 4 5; do curl -fsS http://127.0.0.1:5000/v2/ && break; sleep 1; done
		docker buildx build --load -t 127.0.0.1:5000/runner-fixture:test .
		docker push 127.0.0.1:5000/runner-fixture:test
		started=$(date +%s%3N)
		before=$(cat /sys/class/net/eth0/statistics/rx_bytes)
		npm install --no-audit --no-fund --no-package-lock is-number@7.0.0
		ram=$(cat /sys/fs/cgroup/memory.peak 2>/dev/null || cat /sys/fs/cgroup/memory/memory.max_usage_in_bytes)
		printf 'cold_npm_ms=%s download_bytes=%s peak_ram_bytes=%s disk_free_bytes=%s\n' "$(( $(date +%s%3N) - started ))" "$(( $(cat /sys/class/net/eth0/statistics/rx_bytes) - before ))" "$ram" "$(df -B1 --output=avail /rr-cache | tail -1 | tr -d ' ')"
		printf 'cache\n' >/rr-cache/cache-marker
		test -d "$npm_config_cache"
	`))
	if err := d.Stop(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := d.Clean(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.inspect(ctx, "first", d.name("first")+"-engine"); !errors.Is(err, errMissing) {
		t.Fatalf("assignment Docker daemon remained after cleanup: %v", err)
	}
	if err := d.command(ctx, "image", "inspect", "postgres:16-alpine", "registry:3").Run(); err != nil {
		t.Fatal("private cleanup affected an image on the host daemon")
	}
	second, secondProfile := startGeneralRunner(t, ctx, d, profile, "second", 10)
	if firstProfile.sandbox != secondProfile.sandbox {
		t.Fatal("sequential jobs did not reuse the cache namespace")
	}
	t.Log(run(second, `
		started=$(date +%s%3N)
		before=$(cat /sys/class/net/eth0/statistics/rx_bytes)
		test ! -e /runner/_work/checkout-marker
		test -e /rr-cache/cache-marker
		test -z "$(docker ps -aq)"
		test -z "$(docker image ls -aq)"
		test -z "$(docker volume ls -q)"
		cd /runner/_work
		npm install --offline --no-audit --no-fund --no-package-lock is-number@7.0.0
		node -e 'if (!require("is-number")(42)) process.exit(1)'
		ram=$(cat /sys/fs/cgroup/memory.peak 2>/dev/null || cat /sys/fs/cgroup/memory/memory.max_usage_in_bytes)
		printf 'warm_npm_ms=%s download_bytes=%s cache_kb=%s peak_ram_bytes=%s disk_free_bytes=%s\n' "$(( $(date +%s%3N) - started ))" "$(( $(cat /sys/class/net/eth0/statistics/rx_bytes) - before ))" "$(du -sk /rr-cache | cut -f1)" "$ram" "$(df -B1 --output=avail /rr-cache | tail -1 | tr -d ' ')"
	`))
	if err := d.Stop(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err := d.Clean(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	third, _ := startGeneralRunner(t, ctx, d, profile, "third", 20)
	run(third, "test ! -e /rr-cache/cache-marker")
}

func loadFixtureImages(t *testing.T, ctx context.Context, d docker, item container) {
	t.Helper()
	save := d.command(ctx, "image", "save", "postgres:16-alpine", "registry:3")
	stream, err := save.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := save.Start(); err != nil {
		t.Fatal(err)
	}
	load := d.command(ctx, "container", "exec", "--interactive", item.ID,
		"docker", "--host", "unix://"+engineSocket, "image", "load")
	load.Stdin = stream
	data, loadErr := load.CombinedOutput()
	if loadErr != nil {
		_ = save.Process.Kill()
	}
	if saveErr := save.Wait(); loadErr != nil || saveErr != nil {
		t.Fatalf("load local fixture images: %v %v %s", loadErr, saveErr, data)
	}
}

func TestAndroidCacheLinksUseFreshToolHomes(t *testing.T) {
	root := t.TempDir()
	data, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	d := docker{data: data}
	p := Profile{Image: "fixture:android", CacheKind: "android", CacheVersion: "v1"}
	p.sandbox = cacheKey(Assignment{Profile: "android", InstallationID: 10}, p)
	for _, id := range []string{"first", "second"} {
		args, err := d.prepareSandbox(t.Context(), id, p)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(args, "GRADLE_USER_HOME=/rr-cache/job-homes/"+id+"/gradle") ||
			!slices.Contains(args, "PUB_CACHE=/rr-cache/job-homes/"+id+"/pub") {
			t.Fatalf("missing writable job homes: %v", args)
		}
		work := filepath.Join(data, "caches", p.sandbox, "packages", "job-homes", id)
		for link, target := range map[string]string{
			"gradle/wrapper/dists": "/rr-cache/gradle/wrapper/dists",
			"gradle/caches":        "/rr-cache/gradle/caches",
			"pub/hosted":           "/rr-cache/pub/hosted",
		} {
			if got, err := os.Readlink(filepath.Join(work, link)); err != nil || got != target {
				t.Fatalf("unexpected cache link %s: %s %v", link, got, err)
			}
		}
		if _, err := os.Lstat(filepath.Join(work, "gradle/gradle.properties")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("job credentials directory was reused")
		}
	}
	if err := d.cleanToolHome(t.Context(), "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, "caches", p.sandbox, "packages", "job-homes", "first")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("job-specific tool home was not cleaned")
	}
	if _, err := os.Stat(filepath.Join(data, "caches", p.sandbox, "packages", "gradle", "caches")); err != nil {
		t.Fatal("workspace cleanup erased a persistent cache")
	}
}

func TestManagedGeneralEngineExit(t *testing.T) {
	ctx, d, p := generalFixture(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := d.command(ctx, "container", "create", "--network", "none", "--pull", "never",
		"--entrypoint", "false", p.DockerImage).Output()
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(string(out))
	defer d.command(context.Background(), "container", "rm", "-fv", id).Run()
	err = d.waitForEngine(ctx, container{ID: id, State: "created"})
	if err == nil || !strings.Contains(err.Error(), "exited during startup") || ctx.Err() != nil {
		t.Fatalf("expected early startup failure, got %v", err)
	}
}
