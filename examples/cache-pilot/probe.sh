#!/bin/sh
# Use only in fresh Linux job containers. Never modify the project's registries.
set -eu
source_name=$1
origin=${RUNRS_CACHE_ORIGIN:-}
case "$origin" in
  '') ;;
  https://*) case "${origin#https://}" in */*|*@*|*\?*|*\#*) exit 2;; esac ;;
  *) exit 2 ;;
esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
arch=$(uname -m)
case "$source_name" in
  playwright)
    unset PLAYWRIGHT_DOWNLOAD_HOST PLAYWRIGHT_CHROMIUM_DOWNLOAD_HOST
    if [ -n "$origin" ]; then export PLAYWRIGHT_DOWNLOAD_HOST="$origin/playwright"; fi
    if [ -n "${PILOT_CA:-}" ]; then export NODE_EXTRA_CA_CERTS="$PILOT_CA"; fi
    export PLAYWRIGHT_DOWNLOAD_CONNECTION_TIMEOUT=240000
    for version in 1.52.0 1.62.1; do
      mkdir "$work/$version"
      cd "$work/$version"
      export PLAYWRIGHT_BROWSERS_PATH="$PWD/browsers"
      env -i PATH="$PATH" HOME="$PWD" npm --userconfig=/dev/null --globalconfig="$PWD/empty" \
        install --no-audit --no-fund --ignore-scripts --save-exact "playwright@$version"
      ./node_modules/.bin/playwright install --only-shell chromium
      test -n "$(find browsers -type f -name '*headless*shell' -print -quit)"
    done
    ;;
  npm)
    registry=${origin:+$origin/npm/}
    registry=${registry:-https://registry.npmjs.org/}
    printf '%s\n' '{"name":"cache-pilot","version":"1.0.0","dependencies":{"is-number":"7.0.0","@types/estree":"1.0.6"}}' >package.json
    # Public test fixtures only. Do not copy a project .npmrc or use an auth token.
    npm_public() {
      env -i PATH="$PATH" HOME="$work" NODE_EXTRA_CA_CERTS="${PILOT_CA:-}" npm \
        --registry="$registry" --userconfig=/dev/null --globalconfig="$work/empty" \
        --no-audit --no-fund --ignore-scripts --fetch-retries=0 --no-update-notifier "$@"
    }
    npm_public install --package-lock-only
    node - "$registry" <<'JS'
const lock = require('./package-lock.json')
for (const [name, integrity] of Object.entries({
  'is-number': 'sha512-41Cifkg6e8TylSpdtTpeLVMqvSBEVzTttHvERD741+pnZ8ANv0004MRL43QKPDlK9cGvNp6NZWZUBlbGXYxxng==',
  '@types/estree': 'sha512-AYnb1nQyY49te+VRAVgmzfcgjYS91mY5P0TKUDCLEM+gNnA+3T6rWITXRLYCpahpqSQbN5cE+gHpnPyXjHWxcw=='
})) {
  const pkg = lock.packages['node_modules/'+name]
  if (!pkg.resolved.startsWith(process.argv[2]) || pkg.integrity !== integrity) throw Error(name)
}
JS
    npm_public ci --cache="$work/empty-cache"
    npm_public ls
    ;;
  pypi)
    index=${origin:+$origin/pypi/simple/}
    cat >requirements.txt <<'EOF'
idna==3.10 --hash=sha256:946d195a0d259cbba61165e88e65941f16e9b36ea6ddb97f00452bae8b1287d3
charset-normalizer==3.4.2 --hash=sha256:eba9904b0f38a143592d9fc0e19e2df0fa2e41c3c3745554761c5f6447eedabf --hash=sha256:6c9379d65defcab82d07b2a9dfbfc2e95bc8fe0ebb1b176a3190230a3ef0e07c --hash=sha256:cddf7bd982eaa998934a91f69d182aec997c6c468898efe6679af88283b498d3 --hash=sha256:4e594135de17ab3866138f496755f302b72157d115086d100c3f19370839dd3a
EOF
    env -i PATH="$PATH" HOME="$work" PIP_CONFIG_FILE=/dev/null python3 -m pip --isolated install \
      --disable-pip-version-check --no-cache-dir --retries 0 --target="$work/libs" \
      --only-binary=:all: --require-hashes --index-url="${index:-https://pypi.org/simple/}" \
      ${PILOT_CA:+--cert="$PILOT_CA"} -r requirements.txt
    ;;
  apt)
    archive=https://archive.ubuntu.com/ubuntu
    security=https://security.ubuntu.com/ubuntu
    if [ "$arch" = aarch64 ]; then
      archive=https://ports.ubuntu.com/ubuntu-ports
      if [ -n "$origin" ]; then archive=$origin/apt/ports; fi
      security=$archive
    elif [ -n "$origin" ]; then
      archive=$origin/apt/archive
      security=$origin/apt/security
    fi
    # A separate list directory prevents fallback to previously fetched indexes.
    chmod 755 "$work"
    mkdir lists
    printf '%s\n' "deb $archive noble main" "deb $archive noble-updates main" "deb $security noble-security main" >pilot.list
    pilot_apt() {
      ${PILOT_SUDO:-} apt-get -o Acquire::Retries=0 -o Acquire::Languages=none \
        -o Acquire::https::CaInfo="${PILOT_CA:-/etc/ssl/certs/ca-certificates.crt}" \
        -o Dir::Etc::sourcelist="$work/pilot.list" -o Dir::Etc::sourceparts=- \
        -o Dir::State::lists="$work/lists" -o APT::Update::Error-Mode=any "$@"
    }
    pilot_apt update
    pilot_apt install --reinstall -y --no-install-recommends jq
    jq --version
    if [ -n "${PILOT_SUDO:-}" ];then sudo rm -rf "$work/lists";fi
    ;;
  node)
    base=https://nodejs.org
    if [ -n "$origin" ];then base=$origin/node;fi
    case "$arch" in
      aarch64) cpu=arm64;digest=8cf30ff7250f9463b53c18f89c6c606dfda70378215b2c905d0a9a8b08bd45e0;;
      x86_64) cpu=x64;digest=9d942932535988091034dc94cc5f42b6dc8784d6366df3a36c4c9ccb3996f0c2;;
      *) exit 2;;
    esac
    file=node-v22.14.0-linux-$cpu.tar.gz
    for part in index.json "v22.14.0/$file"; do
      curl -q --fail --silent --show-error ${PILOT_CA:+--cacert "$PILOT_CA"} "$base/dist/$part" -o "${part##*/}"
    done
    grep -q 'v22.14.0' index.json
    echo "$digest  $file" | sha256sum -c -
    tar xf "$file"
    "./${file%.tar.gz}/bin/node" --version
    ;;
  *) exit 2;;
esac
