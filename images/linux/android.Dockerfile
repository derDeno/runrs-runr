ARG RUNNER_BASE=runrs-runr-linux:2.339.1
FROM ${RUNNER_BASE}
LABEL io.runrs-runr.runner.universal=0
ARG TARGETARCH
USER root
RUN test "$TARGETARCH" = amd64 \
    && apt-get update \
    && apt-get install -y --no-install-recommends openjdk-21-jdk-headless \
    && rm -rf /var/lib/apt/lists/* \
    && install -d -o runner -g runner /opt/flutter /opt/android
ENV JAVA_HOME=/usr/lib/jvm/java-21-openjdk-amd64 \
    ANDROID_HOME=/opt/android \
    ANDROID_SDK_ROOT=/opt/android \
    FLUTTER_SUPPRESS_ANALYTICS=true \
    CI=true
ENV PATH="/opt/flutter/bin:/opt/android/cmdline-tools/latest/bin:/opt/android/platform-tools:${JAVA_HOME}/bin:${PATH}"
USER runner
RUN set -eu; \
    curl -fsSL "https://storage.googleapis.com/flutter_infra_release/releases/stable/linux/flutter_linux_3.50.1-stable.tar.xz" -o /tmp/flutter.tar.xz; \
    printf '%s\n' '4ad17fc8462fbcef2ba19ff4a78c0a16b7147fde1add8578e267ea62cdb92678  /tmp/flutter.tar.xz' | sha256sum --check; \
    tar -xf /tmp/flutter.tar.xz --strip-components=1 -C /opt/flutter; \
    rm /tmp/flutter.tar.xz; \
    flutter precache --android
RUN set -eu; \
    curl -fsSL "https://dl.google.com/android/repository/commandlinetools-linux-13114758_latest.zip" -o /tmp/android.zip; \
    printf '%s\n' '5fdcc763663eefb86a5b8879697aa6088b041e70  /tmp/android.zip' | sha1sum --check; \
    unzip -q /tmp/android.zip -d /tmp/android; \
    mkdir -p "$ANDROID_HOME/cmdline-tools"; \
    mv /tmp/android/cmdline-tools "$ANDROID_HOME/cmdline-tools/latest"; \
    rm /tmp/android.zip; \
    yes | sdkmanager --sdk_root="$ANDROID_HOME" --licenses >/dev/null; \
    sdkmanager --sdk_root="$ANDROID_HOME" 'platform-tools' 'platforms;android-36' 'build-tools;36.0.0' 'ndk;28.2.13676358'
RUN sdkmanager --sdk_root="$ANDROID_HOME" 'platforms;android-34' 'platforms;android-35' 'cmake;3.22.1' \
    && flutter config --android-sdk "$ANDROID_HOME" --no-analytics
