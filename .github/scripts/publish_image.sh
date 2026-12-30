#!/usr/bin/env bash
set -euo pipefail

target=$1
case "$target" in
  controller) suffix=-controller; platforms=(amd64 arm64) ;;
  linux-runner-base) suffix=-linux; platforms=(amd64 arm64) ;;
  general) suffix=-general; platforms=(amd64 arm64) ;;
  android) suffix=-android; platforms=(amd64) ;;
  *) printf 'Unknown image target: %s\n' "$target" >&2; exit 1 ;;
esac
image="ghcr.io/${GITHUB_REPOSITORY,,}$suffix"
[[ "$BUILD_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
version_alias="$BUILD_VERSION"
if [[ "$IMAGE_TAG" == dev ]]; then version_alias="dev-$BUILD_VERSION"; fi
# A controller image can be repackaged with a new agent at the same
# controller version. Keep an immutable pin alongside the component alias.
VERSION_TAG="$version_alias-g${GITHUB_SHA:0:12}"
tags=(--tag "$image:$VERSION_TAG")
annotations=(--annotation "index:org.opencontainers.image.revision=$GITHUB_SHA"
             --annotation "index:org.opencontainers.image.version=$BUILD_VERSION")
contract=""
if [[ "$target" != controller ]]; then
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
    if [[ "${PUBLISHED_NOW:-}" != true ]]; then
      latest_release=$(gh api "repos/$GITHUB_REPOSITORY/releases/latest" --jq '.tag_name')
      [[ "$latest_release" == "$RELEASE_TAG" ]] || promote_alias=false
    fi
    contract_channel=stable
    ;;
  *) exit 1 ;;
esac

verify_index() {
  jq -e --arg platforms "${platforms[*]}" --arg contract "$contract" --arg revision "$GITHUB_SHA" --arg version "$BUILD_VERSION" \
    '([.manifests[].platform | select(.os == "linux") | .architecture] | unique) == ($platforms | split(" ") | sort)
      and .annotations["org.opencontainers.image.revision"] == $revision
      and .annotations["org.opencontainers.image.version"] == $version
      and ($contract == "" or .annotations["io.runrs-runr.runner.contract"] == $contract)' >/dev/null
}

aliases=()
if [[ "$promote_alias" == true ]]; then
  if [[ -n "$contract" ]]; then
    aliases+=(--tag "$image:$contract_channel-runner-v$contract")
  fi
  aliases+=(--tag "$image:$version_alias" --tag "$image:$IMAGE_TAG")
fi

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
  docker buildx imagetools create "${annotations[@]}" "${tags[@]}" "${sources[@]}"
  docker buildx imagetools inspect --raw "$image:$VERSION_TAG" | verify_index
fi

if (( ${#aliases[@]} > 0 )); then
  docker buildx imagetools create "${aliases[@]}" "$image:$VERSION_TAG"
fi
docker buildx imagetools inspect "$image:$VERSION_TAG"
