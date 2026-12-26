#!/bin/bash
set -euo pipefail
out="$(cd "${1:-dist}" && pwd)"
temp="$(mktemp -d)"
trap 'rm -rf "$temp"' EXIT
(cd "$out" && shasum -a 256 -c SHA256SUMS)
pkg="$temp/测试 distribution"
mkdir "$pkg"
/usr/bin/ditto -x -k "$out/aibj-connect-darwin.zip" "$pkg"
app="$pkg/aibj-connect-darwin/AIBJ Connect.app"
/usr/bin/codesign --verify --strict "$app"
repo="$(cd "$(dirname "$0")/.." && pwd)"
icon="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIconFile' "$app/Contents/Info.plist")"
/usr/bin/iconutil -c iconset "$app/Contents/Resources/$icon" -o "$temp/packaged.iconset"
/usr/bin/lipo "$app/Contents/MacOS/AIBJConnect" -verify_arch x86_64 arm64
"$app/Contents/MacOS/AIBJConnect" --self-test --emit-dock-icon > "$temp/dock.png"
xcrun swift "$repo/scripts/macos/check-icon.swift" "$app" "$temp/packaged.iconset" "$repo/assets/brand" "$temp/dock.png"
bash "$out/install-macos.sh" --archive "$out/aibj-connect-darwin.zip" --verify-only
# Exercise both script entry points with a local argument recorder in place of the helper.
fixture="$temp/fixture/aibj-connect-darwin"
arch=amd64; [[ "$(uname -m)" != arm64 ]] || arch=arm64
mkdir -p "$fixture/bin"
cp "$pkg/aibj-connect-darwin/install-macos.command" "$fixture/"
printf '%s\n' '#!/bin/bash' '[[ $# == 3 && "$1" == test && "$2" == --group && "$3" == stable015 ]] || exit 4' 'echo "group argument received"' > "$fixture/bin/aibj-connect-$arch"
chmod +x "$fixture/bin/aibj-connect-$arch"
(cd "$fixture" && shasum -a 256 bin/* > SHA256SUMS)
(cd "$temp/fixture" && zip -qr "$temp/fixture.zip" aibj-connect-darwin)
real_sha="$(shasum -a 256 "$out/aibj-connect-darwin.zip" | awk '{print $1}')"
fixture_sha="$(shasum -a 256 "$temp/fixture.zip" | awk '{print $1}')"
sed "s/$real_sha/$fixture_sha/g" "$out/install-macos.sh" > "$temp/fixture-bootstrap.sh"
bash "$temp/fixture-bootstrap.sh" --archive "$temp/fixture.zip" test --group stable015 | grep -Fx 'group argument received'
cp "$out/aibj-connect-darwin.zip" "$temp/tampered.zip"
printf x >> "$temp/tampered.zip"
if bash "$out/install-macos.sh" --archive "$temp/tampered.zip" --verify-only; then
  echo 'Tampered ZIP passed.' >&2
  exit 1
fi
