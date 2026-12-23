FROM ubuntu:24.04
ARG TARGETARCH
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl git libicu74 libkrb5-3 libssl3t64 zlib1g \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --uid 10001 --create-home runner \
    && install -d -o runner -g runner /runner
WORKDIR /runner
RUN set -eu; \
    version=2.339.1; \
    case "$TARGETARCH" in \
      amd64) arch=x64; hash=54f810059f43463d2caf9d57fec2fc04fab8f57fd207c6d77be57ff7f07ba11f ;; \
      arm64) arch=arm64; hash=e281e58381a03c67a5f4387b0323ac57c879e24872a46e14570b1ef0690f49d0 ;; \
      *) echo "Unsupported runner architecture" >&2; exit 1 ;; \
    esac; \
    curl --fail --silent --show-error --location \
      "https://github.com/actions/runner/releases/download/v${version}/actions-runner-linux-${arch}-${version}.tar.gz" \
      --output /tmp/runner.tar.gz; \
    printf '%s  %s\n' "$hash" /tmp/runner.tar.gz | sha256sum --check; \
    tar -xzf /tmp/runner.tar.gz; \
    rm /tmp/runner.tar.gz; \
    chown -R runner:runner /runner
COPY --chmod=755 entrypoint.sh /usr/local/bin/runner-entrypoint
USER runner
ENTRYPOINT ["/usr/local/bin/runner-entrypoint"]
