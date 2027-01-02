#!/bin/sh
# Run in the Flutter project root. Only "apk" can qualify an Android migration.
set -eu
export FLUTTER_SUPPRESS_ANALYTICS=true CI=true
config="$(dirname "$0")/android.json"
setting() { jq -er --arg key "$1" '.[$key] | strings | select(length > 0)' "$config"; }
fail() { printf '%s\n' "$*" >&2; exit 1; }

check_wrapper() {
  file=android/gradle/wrapper/gradle-wrapper.properties
  test -s "$file" || fail "No project Gradle wrapper configuration"
  wanted="https://services.gradle.org/distributions/gradle-$(setting gradle)-$(setting gradleDistribution).zip"
  actual=$(sed -n 's/^distributionUrl=//p' "$file" | tr -d '\r\\')
  test "$actual" = "$wanted" || fail "Gradle version or distribution differs from android.json"
  if [ "$1" = apk ]; then
    actual=$(sed -n 's/^distributionSha256Sum=//p' "$file" | tr -d '\r')
    test "$actual" = "$(setting gradleSha256)" || fail "Pin the project Gradle distribution SHA-256"
  fi
}

prepare() {
  test -n "${RUNNER_TEMP:-}" || fail "Missing runner temp directory"
  case "${RUNRS_ANDROID_SDK_URL:-}" in
    https://*) ;;
    *) fail "Configure an approved HTTPS SDK bundle" ;;
  esac
  printf '%s\n' "${RUNRS_ANDROID_SDK_SHA256:-}" | grep -Eq '^[0-9a-f]{64}$' || fail "Missing SDK checksum"
  tools=$(mktemp -d "$RUNNER_TEMP/runrs-android.XXXXXXXX")
  mkdir "$tools/flutter" "$tools/sdk"
  curl -fsS --proto '=https' "$RUNRS_ANDROID_SDK_URL" -o "$tools/sdk.tar.gz"
  echo "$RUNRS_ANDROID_SDK_SHA256  $tools/sdk.tar.gz" | sha256sum --check
  tar -xzf "$tools/sdk.tar.gz" -C "$tools/sdk"
  curl -fsSL --proto '=https' --proto-redir '=https' \
    "https://storage.googleapis.com/flutter_infra_release/releases/stable/linux/flutter_linux_$(setting flutter)-stable.tar.xz" \
    -o "$tools/flutter.tar.xz"
  echo "$(setting flutterLinuxX64Sha256)  $tools/flutter.tar.xz" | sha256sum --check
  tar -xf "$tools/flutter.tar.xz" --strip-components=1 -C "$tools/flutter"
  export ANDROID_HOME="$tools/sdk" ANDROID_SDK_ROOT="$tools/sdk"
  export PATH="$tools/flutter/bin:$tools/sdk/cmdline-tools/latest/bin:$tools/sdk/platform-tools:$PATH"
}

check_sdk() {
  sdk=${ANDROID_HOME:?Missing ANDROID_HOME}
  test -s "$sdk/licenses/android-sdk-license" || fail "No approved SDK licenses installed"
  test -s "$sdk/platforms/android-$(setting compileSdk)/android.jar" || fail "Android platform missing"
  test -x "$sdk/build-tools/$(setting buildTools)/aapt2" || fail "Build tools missing"
  test -x "$sdk/platform-tools/adb" || fail "Platform tools missing"
  test -x "$sdk/cmake/$(setting cmake)/bin/cmake" || fail "CMake missing"
  grep -Fx "Pkg.Revision = $(setting ndk)" "$sdk/ndk/$(setting ndk)/source.properties" || fail "NDK mismatch"
  test -x "$JAVA_HOME/bin/javac" || fail "Missing JDK"
  actual=$("$JAVA_HOME/bin/javac" -version | awk '{print $2}' | cut -d. -f1)
  test "$actual" = "$(setting jdk)" || fail "JDK mismatch"
}

case "${1:-}" in
  bundle) check_wrapper bundle ;;
  apk)
    check_wrapper apk
    test "${RUNRS_ANDROID_LICENSES_APPROVED:-}" = true || fail "SDK license approval missing"
    test "$(uname -sm)" = "Linux x86_64" || fail "Android pilot requires Linux AMD64"
    case "${2:-}" in
      rr-android) ;;
      rr-vm-android)
        test -n "${RUNRS_ANDROID_PACKAGE:-}" || fail "Set the expected debug APK package"
        prepare ;;
      rr-linux-setup) prepare ;;
      *) fail "Unknown Android pilot profile" ;;
    esac
    check_sdk
    flutter --no-version-check config --jdk-dir "$JAVA_HOME" --android-sdk "$ANDROID_HOME"
    ;;
  *) fail "Usage: android.sh bundle | apk PROFILE" ;;
esac
test -s pubspec.lock || fail "Commit the project's pubspec.lock"
actual=$(flutter --no-version-check --version --machine | jq -er .frameworkVersion)
test "$actual" = "$(setting flutter)" || fail "Flutter mismatch"
flutter --no-version-check pub get --enforce-lockfile
flutter --no-version-check test --no-pub
if [ "$1" = bundle ]; then
  flutter --no-version-check build bundle --debug --no-pub --target-platform=android-arm64
  test -s build/flutter_assets/kernel_blob.bin
  echo "PASS Flutter bundle only. APK gate still pending."
else
  env 'ORG_GRADLE_PROJECT_android.builder.sdkDownload=false' flutter --no-version-check build apk --debug --no-pub
  apk=build/app/outputs/flutter-apk/app-debug.apk
  test -s "$apk"
  unzip -tq "$apk"
  badging=$("$ANDROID_HOME/build-tools/$(setting buildTools)/aapt2" dump badging "$apk")
  package=$(printf '%s\n' "$badging" | sed -n "s/^package: name='\([^']*\)'.*/\1/p")
  test -n "$package" || fail "Missing APK package"
  if [ -n "${RUNRS_ANDROID_PACKAGE:-}" ]; then
    test "$package" = "$RUNRS_ANDROID_PACKAGE" || fail "Unexpected APK package"
  fi
  printf 'APK package %s\n' "$package"
  sha256sum "$apk"
fi
