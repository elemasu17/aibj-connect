#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
[[ "$(uname -s)" == Darwin ]] || { echo 'Build both desktop packages on macOS with Xcode command-line tools and Go.' >&2; exit 2; }
sign_windows=false
if [[ "${1:-}" == --sign-windows ]]; then
  shift
  sign_windows=true
  command -v jsign >/dev/null || { echo 'The signed Windows build requires Jsign on PATH.' >&2; exit 2; }
  : "${AIBJ_JSIGN_STORETYPE:?Set the hardware or managed Jsign store type}"
  : "${AIBJ_JSIGN_KEYSTORE:?Set the hardware or managed signing store}"
  : "${AIBJ_JSIGN_ALIAS:?Set the publisher certificate alias}"
  : "${AIBJ_JSIGN_TSA_URL:?Set the RFC 3161 timestamp authority URL}"
fi
[[ $# -le 1 && "${1:-}" != -* ]] || { echo 'Usage: build.sh [--sign-windows] [output-directory]' >&2; exit 2; }
out="${1:-$PWD/dist}"
mkdir -p "$out"
out="$(cd "$out" && pwd)"
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
export LC_ALL=C TZ=UTC COPYFILE_DISABLE=1
hashfile() { /usr/bin/shasum -a 256 "$1" | /usr/bin/awk '{print $1}'; }
sign_windows_file() {
  [[ "$sign_windows" == true ]] || return 0
  local args=(--storetype "$AIBJ_JSIGN_STORETYPE" --keystore "$AIBJ_JSIGN_KEYSTORE" --alias "$AIBJ_JSIGN_ALIAS"
    --alg SHA-256 --tsmode RFC3161 --tsaurl "$AIBJ_JSIGN_TSA_URL")
  if [[ -n "${AIBJ_JSIGN_STOREPASS:+set}" ]]; then args+=(--storepass env:AIBJ_JSIGN_STOREPASS); fi
  jsign "${args[@]}" "$1"
}
release_tag="${AIBJ_RELEASE_TAG:-$(git describe --tags --exact-match HEAD 2>/dev/null || true)}"
# Only tagged builds check aibj.me for updates; local builds leave the version empty.
version_flag="-X main.buildVersion=$release_tag"
for platform in darwin windows; do
  pkg="$stage/aibj-connect-$platform"
  mkdir -p "$pkg/bin" "$pkg/media" "$pkg/assets/brand"
  cp assets/brand/icon-512.png "$pkg/assets/brand/"
  cp README.md LICENSE SECURITY.md CONTRIBUTING.md "$pkg/"
  for doc in README.zh-CN.md README.en.md; do
    if [[ -f "$doc" ]]; then cp "$doc" "$pkg/"; fi
  done
  cp media-README.txt "$pkg/media/README.txt"
  ext=''
  if [[ "$platform" == windows ]]; then ext='.exe'; fi
  for arch in amd64 arm64; do
    CGO_ENABLED=0 GOOS="$platform" GOARCH="$arch" go build -mod=readonly -buildvcs=false -trimpath -ldflags="-s -w $version_flag" -o "$pkg/bin/aibj-connect-$arch$ext" .
    if [[ "$platform" == windows ]]; then sign_windows_file "$pkg/bin/aibj-connect-$arch$ext"; fi
  done
  (cd "$pkg" && /usr/bin/shasum -a 256 bin/* > SHA256SUMS)
  if [[ "$platform" == darwin ]]; then
    install -m 755 install-macos.command "$pkg/"
    app="$pkg/AIBJ Connect.app"
    resources="$app/Contents/Resources"
    mkdir -p "$app/Contents/MacOS" "$resources"
    cp scripts/macos/Info.plist "$app/Contents/"
    # The window shows CFBundleShortVersionString, so tagged builds carry the tag.
    if [[ "$release_tag" =~ ^v([0-9]+\.[0-9]+\.[0-9]+)$ ]]; then
      /usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString ${BASH_REMATCH[1]}" "$app/Contents/Info.plist"
    fi
    /bin/bash scripts/macos/build-icon.sh "$resources/AIBJConnect.icns"
    cp -R "$pkg/bin" "$pkg/media" "$pkg/SHA256SUMS" "$pkg/install-macos.command" "$resources/"
    for action in connect test undo claude-desktop-connect claude-desktop-test claude-desktop-undo; do install -m 755 scripts/macos/action.command "$resources/$action.command"; done
    xcrun clang -fobjc-arc -O2 -arch x86_64 -arch arm64 -mmacosx-version-min=11.0 -framework Cocoa scripts/macos/main.m -o "$app/Contents/MacOS/AIBJConnect"
    /usr/bin/codesign --force --sign - --timestamp=none "$app"
    /usr/bin/codesign --verify --strict "$app"
  else
    cp install-windows.cmd install-windows.ps1 "$pkg/"
    sign_windows_file "$pkg/install-windows.ps1"
    # An x86 Win32 launcher also runs on x64 and Windows on Arm via Windows emulation.
    # Pin the manifest of the native helpers after any publisher signatures are applied.
    flags="-s -w -H=windowsgui -X main.manifestDigest=$(hashfile "$pkg/SHA256SUMS") -X main.launcherVersion=$release_tag"
    launcher="$stage/windows-launcher"
    mkdir -p "$launcher"
    cp go.mod go.sum scripts/windows/*.go "$launcher/"
    go -C scripts/windows/icons build -mod=readonly -trimpath -o "$stage/windows-icons" .
    "$stage/windows-icons" generate assets/brand "$launcher/icon_windows_386.syso"
    CGO_ENABLED=0 GOOS=windows GOARCH=386 go -C "$launcher" build -mod=readonly -buildvcs=false -trimpath -ldflags="$flags" -o "$pkg/AIBJ Connect.exe" .
    "$stage/windows-icons" verify assets/brand "$pkg/AIBJ Connect.exe"
    sign_windows_file "$pkg/AIBJ Connect.exe"
  fi
  archive="aibj-connect-$platform.zip"
  (cd "$stage" && find "aibj-connect-$platform" -exec touch -t 202601010000 {} + &&
    find "aibj-connect-$platform" -print | sort | /usr/bin/zip -Xq "$archive" -@)
done
bash scripts/render-bootstraps.sh "${release_tag:---local}" "$stage" "$stage"
sign_windows_file "$stage/install-windows.ps1"
(cd "$stage" && /usr/bin/shasum -a 256 aibj-connect-{darwin,windows}.zip install-macos.sh install-windows.ps1 > SHA256SUMS)
mv "$stage"/aibj-connect-{darwin,windows}.zip "$stage"/install-{macos.sh,windows.ps1} "$stage/SHA256SUMS" "$out/"
echo "$out"
