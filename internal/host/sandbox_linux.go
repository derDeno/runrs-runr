package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const engineSocket = "/rr-engine/docker.sock"
const imageWork = "/runner/_work"

func (d docker) prepareSandbox(ctx context.Context, id string, profile Profile) ([]string, error) {
	if !identifier.MatchString(id) || !cacheName.MatchString(profile.sandbox) || !filepath.IsAbs(d.data) {
		return nil, errors.New("invalid sandbox location")
	}
	workspace := filepath.Join(d.data, "workspaces", id, "work")
	cache := filepath.Join(d.data, "caches", profile.sandbox)
	if err := createLocal(workspace); err != nil {
		return nil, err
	}
	if err := createLocal(cache); err != nil {
		return nil, err
	}
	args := appendMount(nil, workspace, imageWork)
	args = append(args, "--env", "RUNRS_RUNR_CPUS="+strconv.Itoa(profile.CPUs))
	execution := profile.Linux()
	if execution.Caches != (PackageCaches{}) {
		packages := filepath.Join(cache, "packages")
		if err := createLocal(packages); err != nil {
			return nil, err
		}
		args = appendMount(args, packages, "/rr-cache")
		env, err := packageEnvironment(execution.Caches, packages, filepath.Dir(workspace), id, profile.sandbox)
		if err != nil {
			return nil, err
		}
		args = append(args, env...)
	}
	if execution.Docker {
		args = append(args, "--env", "COMPOSE_PROJECT_NAME="+d.name(id))
		budget, err := d.jobBudget(ctx, id, profile)
		if err != nil {
			return nil, err
		}
		engine, err := d.ensureEngine(ctx, id, profile, budget, cache, workspace)
		if err != nil {
			return nil, err
		}
		args = append(args, budget.args()...)
		args = appendMount(args, filepath.Join(d.data, "workspaces", id, "socket"), "/rr-engine")
		args = append(args, "--env", "DOCKER_HOST=unix://"+engineSocket, "--network", "container:"+engine.ID)
	}
	return args, nil
}

func packageEnvironment(caches PackageCaches, packages, workspace, id, scope string) ([]string, error) {
	var args []string
	if caches.NPM {
		args = append(args, "--env", "npm_config_cache=/rr-cache/npm", "--env", "npm_config_logs_dir="+imageWork+"/.rr-npm-logs")
	}
	if caches.Pip {
		args = append(args, "--env", "PIP_CACHE_DIR=/rr-cache/pip")
	}
	if !caches.Pub && !caches.Gradle {
		return args, nil
	}
	if err := rememberToolHome(workspace, scope); err != nil {
		return nil, err
	}
	// Pub atomically renames downloads from its temporary directory into
	// hosted. Both paths must resolve into the same bind mount.
	home := filepath.Join(packages, "job-homes", id)
	jobHome := "/rr-cache/job-homes/" + id
	var links []string
	if caches.Pub {
		args = append(args, "--env", "PUB_CACHE="+jobHome+"/pub")
		links = append(links, "pub/hosted", "pub/hosted-hashes", "pub/git")
	}
	if caches.Gradle {
		args = append(args, "--env", "GRADLE_USER_HOME="+jobHome+"/gradle")
		links = append(links, "gradle/caches", "gradle/wrapper/dists")
	}
	for _, path := range links {
		if err := prepareCacheLink(home, packages, path); err != nil {
			return nil, err
		}
	}
	return args, nil
}

func rememberToolHome(workspace, key string) error {
	path := filepath.Join(workspace, "android-cache-scope")
	got, err := os.ReadFile(path)
	if err == nil {
		if string(got) == key {
			return nil
		}
		return errors.New("job cache metadata does not match the prepared layout")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return atomicWrite(path, []byte(key))
}

func prepareCacheLink(workspace, packages, cachePath string) error {
	path := filepath.Join(workspace, cachePath)
	if err := createLocal(filepath.Dir(path)); err != nil {
		return err
	}
	if err := createLocal(filepath.Join(packages, cachePath)); err != nil {
		return err
	}
	target := "/rr-cache/" + cachePath
	err := os.Symlink(target, path)
	if errors.Is(err, os.ErrExist) {
		old, readErr := os.Readlink(path)
		if readErr == nil && old == target {
			return nil
		}
		return errors.New("job cache link does not match the prepared layout")
	}
	return err
}

func (d docker) ensureEngine(ctx context.Context, id string, profile Profile, budget jobBudget, cache, workspace string) (container, error) {
	name := d.name(id) + "-engine"
	inner, err := d.inspect(ctx, id, name)
	if errors.Is(err, errMissing) {
		socketDir := filepath.Join(d.data, "workspaces", id, "socket")
		engineData := filepath.Join(cache, "engine")
		for _, path := range []string{socketDir, engineData} {
			if err := createLocal(path); err != nil {
				return container{}, err
			}
		}
		args := []string{"container", "create", "--pull", "never", "--platform", nativeLinuxPlatform, "--privileged", "--cgroupns", "private",
			"--log-driver", "none", "--name", name, "--entrypoint", "dockerd"}
		args = append(args, d.labels(id, profile)...)
		args = append(args, budget.args()...)
		args = append(args, resourceArgs(profile)...)
		args = appendMount(args, workspace, imageWork)
		args = appendMount(args, socketDir, "/rr-engine")
		args = appendMount(args, engineData, "/var/lib/docker")
		args = append(args, "--", profile.DockerImage, "--host=unix://"+engineSocket, "--group=10001",
			"--storage-driver=overlay2", "--exec-opt=native.cgroupdriver=cgroupfs")
		if err := d.command(ctx, args...).Run(); err != nil {
			return container{}, errors.New("cannot create assignment Docker daemon")
		}
		inner, err = d.inspect(ctx, id, name)
	}
	if err != nil {
		return container{}, err
	}
	if inner.ProfileHash != profileHash(profile) || inner.cgroupParent != budget.parent {
		return container{}, errors.New("assignment Docker daemon does not match the prepared profile")
	}
	if err := d.waitForEngine(ctx, inner); err != nil {
		return container{}, err
	}
	if err := d.limitBudget(ctx, budget, profile); err != nil {
		return container{}, err
	}
	if err := d.inner(ctx, inner, "builder", "prune", "--all", "--force", "--filter", "until=24h").Run(); err != nil {
		return container{}, errors.New("cannot prune the assignment builder cache")
	}
	return inner, nil
}

func (d docker) waitForEngine(ctx context.Context, inner container) error {
	if inner.State != "running" {
		if (inner.State != "created" && inner.State != "exited") || d.command(ctx, "container", "start", inner.ID).Run() != nil {
			return errors.New("cannot start assignment Docker daemon")
		}
	}
	for ctx.Err() == nil {
		if d.inner(ctx, inner, "info", "--format", "{{.ServerVersion}}").Run() == nil {
			return nil
		}
		// A failed info probe is normal during startup. A stopped engine
		// cannot recover on its own and would consume the cleanup deadline.
		state, err := d.command(ctx, "container", "inspect", "--format", "{{.State.Status}}", inner.ID).Output()
		if err == nil {
			switch strings.TrimSpace(string(state)) {
			case "exited", "dead":
				return errors.New("assignment Docker daemon exited during startup")
			}
		}
		pause(ctx, 200*time.Millisecond)
	}
	return errors.New("assignment Docker daemon did not become ready")
}

func (d docker) inner(ctx context.Context, item container, args ...string) *exec.Cmd {
	prefix := []string{"container", "exec", item.ID, "docker", "--host", "unix://" + engineSocket}
	return d.command(ctx, append(prefix, args...)...)
}

// Clean operates only on the exact labeled runner and its private Docker daemon.
func (d docker) Clean(ctx context.Context, id string) error {
	item, err := d.Inspect(ctx, id)
	if err == nil {
		if item.State != "created" && item.State != "exited" {
			return errors.New("runner is still active")
		}
		err = d.Remove(ctx, item)
	}
	if err != nil && !errors.Is(err, errMissing) {
		return err
	}
	inner, err := d.inspect(ctx, id, d.name(id)+"-engine")
	if err == nil {
		if err := d.cleanupEngine(ctx, inner); err != nil {
			return err
		}
	}
	if err != nil && !errors.Is(err, errMissing) {
		return err
	}
	if d.data == "" {
		return nil
	}
	if err := d.cleanToolHome(ctx, id); err != nil {
		return err
	}
	return d.removeScope(ctx, filepath.Join(d.data, "workspaces"), id)
}

func (d docker) cleanToolHome(ctx context.Context, id string) error {
	if !identifier.MatchString(id) {
		return errors.New("invalid job cleanup identifier")
	}
	path := filepath.Join(d.data, "workspaces", id, "android-cache-scope")
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !cacheName.MatchString(string(key)) {
		return errors.New("unexpected job cache metadata")
	}
	return d.removeScope(ctx, filepath.Join(d.data, "caches", string(key), "packages", "job-homes"), id)
}

func (d docker) cleanupEngine(ctx context.Context, inner container) error {
	if err := d.waitForEngine(ctx, inner); err != nil {
		return err
	}
	if err := d.clearInner(ctx, inner, "container", []string{"ls", "--all", "--quiet"}, []string{"rm", "--force", "--volumes"}); err != nil {
		return err
	}
	if err := d.clearInner(ctx, inner, "image", []string{"ls", "--all", "--quiet"}, []string{"rm", "--force"}); err != nil {
		return err
	}
	for _, args := range [][]string{{"network", "prune", "--force"}, {"volume", "prune", "--all", "--force"}} {
		if err := d.inner(ctx, inner, args...).Run(); err != nil {
			return errors.New("cannot remove private job networks or volumes")
		}
	}
	// Child containers can create root-owned build output in the shared path.
	if err := d.command(ctx, "container", "exec", inner.ID, "find", imageWork, "-mindepth", "1", "-maxdepth", "1",
		"-exec", "rm", "-rf", "--", "{}", "+").Run(); err != nil {
		return errors.New("cannot remove the private job workspace")
	}
	if err := d.Stop(ctx, inner); err != nil {
		return err
	}
	return d.Remove(ctx, inner)
}

func (d docker) clearInner(ctx context.Context, inner container, kind string, list, remove []string) error {
	list = append([]string{kind}, list...)
	remove = append([]string{kind}, remove...)
	data, err := d.inner(ctx, inner, list...).Output()
	if err != nil {
		return fmt.Errorf("cannot list private job %ss", kind)
	}
	seen := map[string]bool{}
	for _, id := range strings.Fields(string(data)) {
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := d.inner(ctx, inner, append(remove, id)...).Run(); err != nil {
			return fmt.Errorf("cannot remove a private job %s", kind)
		}
	}
	return nil
}

func appendMount(args []string, source, target string) []string {
	return append(args, "--mount", "type=bind,source="+source+",target="+target)
}

func createLocal(path string) error {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, ",\r\n") {
		return errors.New("invalid bind-mount location")
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return errors.New("bind-mount location must not traverse symlinks")
	}
	return nil
}

func (d docker) cacheSize(ctx context.Context, key string) (uint64, error) {
	if !cacheName.MatchString(key) {
		return 0, errors.New("invalid cache namespace")
	}
	raw, err := d.scopeCommand(ctx, filepath.Join(d.data, "caches", key), "du", "-sk", "/rr-scope")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return 0, errors.New("cache helper returned no usage")
	}
	size, err := strconv.ParseUint(fields[0], 10, 54)
	return size * 1024, err
}

func (d docker) evictCache(ctx context.Context, key string) error {
	if !cacheName.MatchString(key) {
		return errors.New("invalid cache namespace")
	}
	return d.removeScope(ctx, filepath.Join(d.data, "caches"), key)
}

func (d docker) removeScope(ctx context.Context, base, name string) error {
	if err := removeChild(base, name); !errors.Is(err, os.ErrPermission) {
		return err
	}
	// Both package installation and private Docker can leave root-owned files.
	if _, err := d.scopeCommand(ctx, filepath.Join(base, name), "find", "/rr-scope", "-mindepth", "1", "-maxdepth", "1", "-exec", "rm", "-rf", "--", "{}", "+"); err != nil {
		return err
	}
	return removeChild(base, name)
}

func (d docker) scopeCommand(ctx context.Context, scope, command string, values ...string) ([]byte, error) {
	if !filepath.IsAbs(scope) || strings.ContainsAny(scope, ",\r\n") {
		return nil, errors.New("invalid maintenance location")
	}
	if _, err := os.Lstat(scope); errors.Is(err, os.ErrNotExist) && command == "du" {
		return []byte("0"), nil
	}
	resolved, err := filepath.EvalSymlinks(scope)
	if err != nil || resolved != scope {
		return nil, errors.New("maintenance directory has an unexpected location")
	}
	args := []string{"run", "--rm", "--pull", "never", "--platform", nativeLinuxPlatform, "--network", "none", "--log-driver", "none",
		"--cap-drop", "ALL", "--cap-add", "DAC_OVERRIDE", "--entrypoint", command}
	args = appendMount(args, scope, "/rr-scope")
	if command == "du" {
		args[len(args)-1] += ",readonly"
	}
	image := d.gcImage
	if image == "" {
		image = DefaultDockerImage
	}
	args = append(args, "--", image)
	args = append(args, values...)
	out, err := d.command(ctx, args...).Output()
	if err != nil {
		return nil, errors.New("workspace or cache maintenance helper failed")
	}
	return out, nil
}
