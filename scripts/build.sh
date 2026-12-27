#!/bin/sh
# Run from the repository root. Refuse to mix artifacts from different builds.
set -eu
out=${1:-dist}
mkdir "$out"
export CGO_ENABLED=0 LC_ALL=C
for platform in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64
do
    os=${platform%/*}
    arch=${platform#*/}
    file="forgekeep-$os-$arch"
    if [ "$os" = windows ]; then file="$file.exe"; fi
    echo "Building $file"
    GOOS="$os" GOARCH="$arch" go build -trimpath -buildvcs=false -o "$out/$file" ./cmd/forgekeep
done
cd "$out"
if command -v sha256sum >/dev/null 2>&1; then
    sha256sum forgekeep-* > SHA256SUMS
    sha256sum -c SHA256SUMS
else
    shasum -a 256 forgekeep-* > SHA256SUMS
    shasum -a 256 -c SHA256SUMS
fi
