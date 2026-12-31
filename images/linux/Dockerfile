FROM docker:29.10.2-cli AS docker_tools
FROM ubuntu:24.04
ARG TARGETARCH
ARG GITHUB_RUNNER_VERSION=2.339.1
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl git libicu74 libkrb5-3 libssl3t64 zlib1g \
      bzip2 gzip jq openssh-client sudo tar unzip wget xz-utils zip zstd \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --uid 10001 --create-home runner \
    && install -d -o runner -g runner /runner /opt/hostedtoolcache \
    && groupadd rr-sudo \
    && printf '%s\n' '%rr-sudo ALL=(ALL:ALL) NOPASSWD: ALL' > /etc/sudoers.d/rr-sudo \
    && chmod 0440 /etc/sudoers.d/rr-sudo \
    && visudo -c \
    && ln -s /rr-engine/docker.sock /var/run/docker.sock
COPY --from=docker_tools /usr/local/bin/docker /usr/local/bin/docker
COPY --from=docker_tools /usr/local/libexec/docker/cli-plugins/ /usr/local/libexec/docker/cli-plugins/
ENV AGENT_TOOLSDIRECTORY=/opt/hostedtoolcache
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
LABEL io.runrs-runr.github-runner.version=$GITHUB_RUNNER_VERSION org.opencontainers.image.version=devel \
      io.runrs-runr.runner.universal=1
USER runner
ENTRYPOINT ["/usr/local/bin/runner-entrypoint"]
