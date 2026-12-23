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

func TestManagedGeneralDockerLifecycle(t *testing.T) {
	image, data := os.Getenv("RUNNER_RUNNER_TEST_GENERAL"), os.Getenv("RUNNER_RUNNER_TEST_DATA")
	if image == "" || data == "" {
		t.Skip("set RUNNER_RUNNER_TEST_GENERAL and RUNNER_RUNNER_TEST_DATA on a Linux Docker host")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	d := docker{socket: "/var/run/docker.sock", host: fmt.Sprintf("test-%x", randBytes()[:6]), data: data}
	profile := Profile{Image: image, CPUs: 2, MemoryBytes: 3 << 30, MinFreeBytes: 512 << 20,
		CacheKind: "general", CacheVersion: "offline-smoke", DockerImage: "docker:29.10.2-dind", DockerRAM: 2 << 30, DockerMilliCPU: 1200}
	makeRunner := func(id string, install int64) (container, Profile) {
		t.Helper()
		p := profile
		p.sandbox = cacheKey(Assignment{ID: id, InstallationID: install, Profile: "general"}, p)
		t.Cleanup(func() {
			recovery, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if item, err := d.Inspect(recovery, id); err == nil && item.State == "running" {
				_ = d.Stop(recovery, item)
			}
			_ = d.Clean(recovery, id)
			_ = d.evictCache(recovery, p.sandbox)
		})
		item, err := d.Create(ctx, id, p)
		if err != nil {
			t.Fatal(err)
		}
		if data, err := d.command(ctx, "container", "start", item.ID).CombinedOutput(); err != nil {
			t.Fatalf("start managed fixture: %v: %s", err, data)
		}
		return item, p
	}
	run := func(r container, body string) string {
		t.Helper()
		data, err := d.command(ctx, "container", "exec", r.ID, "sh", "-ec", body).CombinedOutput()
		if err != nil {
			t.Fatalf("run managed fixture: %v: %s", err, data)
		}
		return strings.TrimSpace(string(data))
	}
	first, firstProfile := makeRunner("first", 10)
	inner, err := d.inspect(ctx, "first", d.name("first")+"-engine")
	if err != nil {
		t.Fatal(err)
	}
	loadFixtureImages(t, ctx, d, inner)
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
	second, secondProfile := makeRunner("second", 10)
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
	third, _ := makeRunner("third", 20)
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
	if err := d.cleanToolHome("first"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, "caches", p.sandbox, "packages", "job-homes", "first")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("job-specific tool home was not cleaned")
	}
	if _, err := os.Stat(filepath.Join(data, "caches", p.sandbox, "packages", "gradle", "caches")); err != nil {
		t.Fatal("workspace cleanup erased a persistent cache")
	}
}
