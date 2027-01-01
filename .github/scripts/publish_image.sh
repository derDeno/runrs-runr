#!/usr/bin/env bash
set -euo pipefail

target=$1
case "$target" in
  cache) suffix=-cache; platforms=(amd64 arm64) ;;
  controller) suffix=-controller; platforms=(amd64 arm64) ;;
  linux-runner-base) suffix=-linux; platforms=(amd64 arm64) ;;
  general) suffix=-general; platforms=(amd64 arm64) ;;
  android) suffix=-android; platforms=(amd64) ;;
  *) printf 'Unknown image target: %s\n' "$target" >&2; exit 1 ;;
esac
image="ghcr.io/$(printf '%s' "$GITHUB_REPOSITORY" | tr '[:upper:]' '[:lower:]')$suffix"
[[ "$BUILD_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
VERSION_TAG="$BUILD_VERSION-g${GITHUB_SHA:0:12}"
annotations=(--annotation "index:org.opencontainers.image.revision=$GITHUB_SHA"
             --annotation "index:org.opencontainers.image.version=$BUILD_VERSION")
contract=""
if [[ "$target" == linux-runner-base || "$target" == general || "$target" == android ]]; then
  contract=$(cat internal/host/runner_contract)
  [[ "$contract" =~ ^[1-9][0-9]*$ ]]
  annotations+=(--annotation "index:io.runrs-runr.runner.contract=$contract")
fi

promote_alias=true
case "$IMAGE_TAG" in
  dev)
    # A rerun of an older commit can publish its immutable tag. The branch
    # pointer is advanced only by a build of the current dev head.
    branch_head=$(gh api "repos/$GITHUB_REPOSITORY/git/ref/heads/dev" --jq '.object.sha')
    [[ "$branch_head" == "$GITHUB_SHA" ]] || promote_alias=false
    contract_channel=dev
    ;;
  latest)
    # A fast-forward can build the same SHA twice with different download
    # channels embedded in the controller. Give stable builds their own pin.
    VERSION_TAG+="-stable"
    if [[ "${PUBLISHED_NOW:-}" != true ]]; then
      latest_release=$(gh api "repos/$GITHUB_REPOSITORY/releases/latest" --jq '.tag_name')
      [[ "$latest_release" == "$RELEASE_TAG" ]] || promote_alias=false
    fi
    contract_channel=stable
    ;;
  *) exit 1 ;;
esac
annotations+=(--annotation "index:io.runrs-runr.channel=$contract_channel")

verify_index() {
  jq -e --arg platforms "${platforms[*]}" --arg contract "$contract" --arg revision "$GITHUB_SHA" \
    --arg version "$BUILD_VERSION" --arg channel "$contract_channel" \
    '([.manifests[].platform | select(.os == "linux") | .architecture] | unique) == ($platforms | split(" ") | sort)
      and .annotations["org.opencontainers.image.revision"] == $revision
      and .annotations["org.opencontainers.image.version"] == $version
      and .annotations["io.runrs-runr.channel"] == $channel
      and ($contract == "" or .annotations["io.runrs-runr.runner.contract"] == $contract)' >/dev/null
}

if existing=$(docker buildx imagetools inspect --raw "$image:$VERSION_TAG" 2>&1); then
  verify_index <<<"$existing"
else
  if [[ "$existing" != *"not found"* ]]; then
    printf '%s\n' "$existing" >&2
    exit 1
  fi
  sources=()
  for arch in "${platforms[@]}"; do
    digest=$(cat "digests/$target-$arch")
    [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]
    sources+=("$image@$digest")
  done
  docker buildx imagetools create "${annotations[@]}" --tag "$image:$VERSION_TAG" "${sources[@]}"
  docker buildx imagetools inspect --raw "$image:$VERSION_TAG" | verify_index
fi

if [[ "$promote_alias" == true ]]; then
  aliases=(--tag "$image:$IMAGE_TAG")
  if [[ -n "$contract" ]]; then
    aliases+=(--tag "$image:$contract_channel-runner-v$contract")
  fi
  # A new agent can repackage an unchanged controller. Keep the stable
  # numeric tag when a later dev build reuses that controller version.
  owner=dev
  if [[ "$IMAGE_TAG" == dev ]]; then
    if current=$(docker buildx imagetools inspect --raw "$image:$BUILD_VERSION" 2>&1); then
      owner=$(jq -r '.annotations["io.runrs-runr.channel"] // "stable"' <<<"$current")
    elif [[ "$current" != *"not found"* ]]; then
      printf '%s\n' "$current" >&2
      exit 1
    fi
  fi
  if [[ "$IMAGE_TAG" == latest || "$owner" == dev ]]; then
    aliases+=(--tag "$image:$BUILD_VERSION")
  fi
  docker buildx imagetools create "${aliases[@]}" "$image:$VERSION_TAG"
fi
docker buildx imagetools inspect "$image:$VERSION_TAG"
