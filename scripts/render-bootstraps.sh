#!/bin/bash
set -euo pipefail
[[ $# == 3 ]] || { echo 'Usage: render-bootstraps.sh TAG|--local ZIP_DIRECTORY OUTPUT_DIRECTORY' >&2; exit 2; }
tag="$1"
archives="$2"
out="$3"
if [[ "$tag" != --local && ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo 'Expected a release tag such as v0.1.5, or --local.' >&2
  exit 2
fi
templates="$(cd "$(dirname "$0")" && pwd)"
for filename in aibj-connect-{darwin,windows}.zip; do
  [[ -f "$archives/$filename" ]] || { echo "Missing $filename" >&2; exit 2; }
done
for filename in install-macos.sh install-windows.ps1; do
  [[ ! -e "$out/$filename" ]] || { echo "Use a fresh output directory: $out/$filename already exists" >&2; exit 2; }
done
mkdir -p "$out"
for platform in darwin windows; do
  archive="aibj-connect-$platform.zip"
  digest="$(/usr/bin/shasum -a 256 "$archives/$archive" | /usr/bin/awk '{print $1}')"
  url=''
  if [[ "$tag" != --local ]]; then url="https://aibj.me/downloads/connect/$tag/$archive"; fi
  script=install-windows.ps1
  if [[ "$platform" == darwin ]]; then script=install-macos.sh; fi
  sed -e "s|@ZIP_URL@|$url|g" -e "s|@ZIP_SHA256@|$digest|g" "$templates/$script" > "$out/$script"
done
chmod 755 "$out/install-macos.sh"
