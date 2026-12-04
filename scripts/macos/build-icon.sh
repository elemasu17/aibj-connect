#!/bin/bash
set -euo pipefail
brand="$(dirname "$0")/../../assets/brand"
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
iconset="$stage/AIBJConnect.iconset"
mkdir "$iconset"

for pixels in 16 32 64 128 256 512 1024; do
  case "$pixels" in
    16|32|512) cp "$brand/icon-$pixels.png" "$stage/$pixels.png" ;;
    *) /usr/bin/sips -s format png -z "$pixels" "$pixels" "$brand/icon.svg" --out "$stage/$pixels.png" >/dev/null ;;
  esac
done
for points in 16 32 128 256 512; do
  cp "$stage/$points.png" "$iconset/icon_${points}x${points}.png"
  cp "$stage/$((points * 2)).png" "$iconset/icon_${points}x${points}@2x.png"
done
/usr/bin/iconutil -c icns "$iconset" -o "$1"
