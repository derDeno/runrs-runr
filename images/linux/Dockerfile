FROM ubuntu:24.04
ARG TARGETARCH
ARG GITHUB_RUNNER_VERSION=2.339.1
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl git libicu74 libkrb5-3 libssl3t64 zlib1g \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --uid 10001 --create-home runner \
    && install -d -o runner -g runner /runner
WORKDIR /runner
RUN --mount=type=bind,source=fetch-actions-runner.sh,target=/tmp/fetch-actions-runner.sh \
    set -eu; \
    test "$(sh /tmp/fetch-actions-runner.sh --version)" = "$GITHUB_RUNNER_VERSION"; \
    case "$TARGETARCH" in \
      amd64) platform=linux-x64 ;; \
      arm64) platform=linux-arm64 ;; \
      *) echo "Unsupported runner architecture" >&2; exit 1 ;; \
    esac; \
    archive="$(sh /tmp/fetch-actions-runner.sh "$platform" /tmp)"; \
    tar -xzf "$archive"; \
    rm "$archive"; \
    chown -R runner:runner /runner
COPY --chmod=755 entrypoint.sh /usr/local/bin/runner-entrypoint
LABEL io.runrs-runr.github-runner.version=$GITHUB_RUNNER_VERSION org.opencontainers.image.version=devel
USER runner
ENTRYPOINT ["/usr/local/bin/runner-entrypoint"]
