#!/bin/bash
set -euo pipefail
umask 077
url='@ZIP_URL@'
expected='@ZIP_SHA256@'
[[ "$expected" =~ ^[0-9a-f]{64}$ ]] || { echo 'Use install-macos.sh from the packaged release.' >&2; exit 2; }
[[ "$(uname -s)" == Darwin ]] || { echo 'macOS required.' >&2; exit 1; }
temp="$(mktemp -d)"
trap 'rm -rf "$temp"' EXIT
if [[ "${1:-}" == '--archive' ]]; then
  [[ $# -ge 2 ]] || { echo 'Missing ZIP file.' >&2; exit 2; }
  cp -- "$2" "$temp/package.zip"
  shift 2
else
  [[ -n "$url" ]] || { echo 'For a local build, pass --archive PATH_TO_ZIP.' >&2; exit 2; }
  /usr/bin/curl --proto '=https' --fail --show-error --retry 2 -o "$temp/package.zip" "$url"
fi
actual="$(/usr/bin/shasum -a 256 "$temp/package.zip" | /usr/bin/awk '{print $1}')"
[[ "$actual" == "$expected" ]] || { echo 'ZIP SHA-256 mismatch.' >&2; exit 1; }
if [[ "${1:-}" == '--verify-only' ]]; then echo 'ZIP SHA-256 verified.'; exit 0; fi
/usr/bin/ditto -x -k "$temp/package.zip" "$temp"
/bin/bash "$temp/aibj-connect-darwin/install-macos.command" "$@"
