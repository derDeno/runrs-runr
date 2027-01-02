#!/bin/sh
# Run from the checked-out profile-migration directory inside one disposable job.
set -eu
profile=$1
job=$2
case "$profile" in
  vm-node|vm-setup|vm-docker)
    test "$profile" = "vm-$job"
    test "$(id -u)" != 0
    grep -Eq '^NoNewPrivs:[[:space:]]+1$' /proc/self/status ;;
  *) test "$(id -un)" = runner ;;
esac
case "$profile" in
  rr-linux)
    test "$job" = node
    grep -Eq '^NoNewPrivs:[[:space:]]+1$' /proc/self/status
    if sudo -n true 2>/dev/null; then exit 1; fi ;;
  rr-linux-setup)
    test "$job" = setup
    sudo -n true ;;
  rr-linux-docker)
    test "$job" = docker
    sudo -n true ;;
  vm-node|vm-setup|vm-docker) ;;
  rr-general) sudo -n true ;;
  *) exit 2 ;;
esac
case "$profile" in
  vm-docker)
    socket="/run/user/$(id -u)/docker.sock"
    test -S "$socket"
    test "$(stat -c %u "$socket")" = "$(id -u)"
    unset DOCKER_CONTEXT
    export DOCKER_HOST="unix://$socket"
    docker info --format '{{json .SecurityOptions}}' | grep -q 'name=rootless' ;;
  rr-general|rr-linux-docker)
    test "${DOCKER_HOST:-}" = unix:///rr-engine/docker.sock
    test -S /rr-engine/docker.sock
    test "$(readlink /var/run/docker.sock)" = /rr-engine/docker.sock ;;
  *)
    test -z "${DOCKER_HOST:-}"
    test ! -S /rr-engine/docker.sock
    test ! -S /var/run/docker.sock ;;
esac

case "$job" in
  node|setup)
    npm ci --no-fund --no-audit --ignore-scripts
    npm test
    if [ "$job" = setup ]; then
      if [ "$profile" != vm-setup ]; then
        sudo -n apt-get update -qq
        sudo -n apt-get install -y --no-install-recommends python3 tree
      fi
      python3 -c 'import json,subprocess; assert json.loads(subprocess.check_output(["tree","-J","-L","1","."]))[0]["type"] == "directory"'
      export PLAYWRIGHT_BROWSERS_PATH="$PWD/.pilot-browsers"
      if [ "$profile" = vm-setup ]; then
        ./node_modules/.bin/playwright install --only-shell chromium
      else
        ./node_modules/.bin/playwright install --with-deps --only-shell chromium
      fi
      npm run browser
    fi ;;
  docker)
    docker version
    docker compose version
    docker buildx version
    dir=$(mktemp -d)
    tag=profile-probe:$(basename "$dir" | tr '[:upper:]' '[:lower:]')
    trap 'docker image rm "$tag" >/dev/null 2>&1 || true; rm -rf "$dir"' EXIT
    printf '%s\n' 'FROM scratch' 'COPY message /message' 'LABEL runrs.pilot=verified' >"$dir/Dockerfile"
    printf 'profile probe\n' >"$dir/message"
    docker buildx build --network=none --load --tag "$tag" "$dir"
    test "$(docker image inspect --format '{{index .Config.Labels "runrs.pilot"}}' "$tag")" = verified ;;
  *) exit 2 ;;
esac
printf 'PASS %s / %s (%s)\n' "$profile" "$job" "$(uname -m)"
