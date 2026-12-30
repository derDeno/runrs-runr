ARG RUNNER_BASE=runrs-runr-linux:2.339.1
FROM docker:29.10.2-cli AS docker_tools
FROM ${RUNNER_BASE}
ARG TARGETARCH
USER root
RUN apt-get update && apt-get install -y --no-install-recommends \
      build-essential ffmpeg gh jq openssh-client python3 python3-pip python3-venv \
      rsync sudo unzip wget xz-utils zip \
    && rm -rf /var/lib/apt/lists/*
COPY --from=docker_tools /usr/local/bin/docker /usr/local/bin/docker
COPY --from=docker_tools /usr/local/libexec/docker/cli-plugins/ /usr/local/libexec/docker/cli-plugins/
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) arch=x64; hash=bdebee276e58d0ef5448f3d5ac12c67daa963dd5e0a9bb621a53d1cefbc852fd ;; \
      arm64) arch=arm64; hash=a06d42807fb500f7459e5f3fa6cb431447352826ee6f07e14adfeec58a1b3210 ;; \
      *) echo "Unsupported Node architecture" >&2; exit 1 ;; \
    esac; \
    archive=node-v24.12.0-linux-${arch}.tar.xz; \
    curl -fsSL "https://nodejs.org/dist/v24.12.0/$archive" -o "/tmp/$archive"; \
    printf '%s  %s\n' "$hash" "/tmp/$archive" | sha256sum --check; \
    tar -xf "/tmp/$archive" --strip-components=1 -C /usr/local; \
    rm "/tmp/$archive"
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/playwright/browsers
RUN npm install --prefix /opt/playwright --no-audit --no-fund @playwright/test@1.62.1 \
    && /opt/playwright/node_modules/.bin/playwright install --with-deps chromium \
    && chmod -R a+rX /opt/playwright \
    && npm cache clean --force \
    && rm -rf /var/lib/apt/lists/*
RUN printf '%s\n' 'runner ALL=(ALL:ALL) NOPASSWD: ALL' > /etc/sudoers.d/runner \
    && chmod 0440 /etc/sudoers.d/runner \
    && visudo -c \
    && ln -s /rr-engine/docker.sock /var/run/docker.sock
LABEL io.runrs-runr.runner.sudo=true
USER runner
