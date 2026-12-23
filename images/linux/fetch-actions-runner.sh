#!/bin/sh
set -eu

version=2.339.1
if [ "$1" = --version ]; then
    printf '%s\n' "$version"
    exit 0
fi
platform=$1
directory=$2
filename="actions-runner-$platform-$version.tar.gz"
url="https://github.com/actions/runner/releases/download/v$version/$filename"

case "$platform" in
    linux-x64) checksum=54f810059f43463d2caf9d57fec2fc04fab8f57fd207c6d77be57ff7f07ba11f ;;
    linux-arm64) checksum=e281e58381a03c67a5f4387b0323ac57c879e24872a46e14570b1ef0690f49d0 ;;
    osx-arm64) checksum=7858ee3f0b31047857e4d2a5ab1858ac57dc585152033cc3c806434376826962 ;;
    license)
        filename=actions-runner-LICENSE.txt
        url="https://raw.githubusercontent.com/actions/runner/v$version/LICENSE"
        checksum=621a1e0b6163b9d63fe780b9d6f5a7f775a5781065024a1ebf8010726c44cec1
        ;;
    *) echo "Unsupported GitHub Actions runner platform: $platform" >&2; exit 1 ;;
esac

output="$directory/$filename"
curl --fail --silent --show-error --location --retry 3 "$url" --output "$output"
printf '%s  %s\n' "$checksum" "$output" | sha256sum --check >&2
printf '%s\n' "$output"
