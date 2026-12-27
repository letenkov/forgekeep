#!/bin/sh
# Check the exact file set and canonical manifest before upload or publication.
set -eu
cd "${1:-dist}"
export LC_ALL=C
set -- forgekeep-darwin-amd64 forgekeep-darwin-arm64 \
    forgekeep-linux-amd64 forgekeep-linux-arm64 \
    forgekeep-windows-amd64.exe forgekeep-windows-arm64.exe

for file in "$@" SHA256SUMS; do
    if [ ! -f "$file" ] || [ ! -s "$file" ] || [ -L "$file" ]; then
        echo "Missing or invalid file: $file" >&2
        exit 1
    fi
done
count=0
for file in ./* ./.[!.]* ./..?*; do
    if [ -e "$file" ] || [ -L "$file" ]; then
        count=$((count + 1))
    fi
done
if [ "$count" -ne "$(($# + 1))" ]; then
    echo "Unexpected files in build directory" >&2
    exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
    sums=$(sha256sum "$@")
else
    sums=$(shasum -a 256 "$@")
fi
printf '%s\n' "$sums" | cmp - SHA256SUMS
