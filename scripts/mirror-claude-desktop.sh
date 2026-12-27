#!/bin/bash
# Copy the current Claude Desktop installers from Anthropic into the AIBJ R2
# mirror. Run on a Mac that can reach downloads.claude.ai:
#   bash scripts/mirror-claude-desktop.sh <work-dir> [--upload]
# Without --upload it only downloads, checks and writes latest.json.
# Uploading uses `wrangler r2 object put` against the bucket behind aibj.me.
set -euo pipefail
[[ $# -ge 1 ]] || { echo 'Usage: mirror-claude-desktop.sh WORK_DIR [--upload]' >&2; exit 2; }
work="$1"
upload="${2:-}"
bucket="${AIBJ_R2_BUCKET:-aibj-codex-local}"
mkdir -p "$work"
work="$(cd "$work" && pwd)"
platforms=(darwin/universal/dmg win32/x64/msix win32/arm64/msix)
version=''
declare -a files=()
for platform in "${platforms[@]}"; do
  location="$(curl -fsS -o /dev/null -w '%{redirect_url}' "https://api.anthropic.com/api/desktop/$platform/latest/redirect")"
  [[ "$location" =~ ^https://downloads\.claude\.ai/releases/${platform%/*}/([0-9.]+)/(Claude-[0-9a-f]{40}\.${platform##*/})$ ]] ||
    { echo "Unexpected download location for $platform: $location" >&2; exit 1; }
  this="${BASH_REMATCH[1]}"; file="${BASH_REMATCH[2]}"
  [[ -z "$version" || "$version" == "$this" ]] || { echo "Platforms disagree on the version: $version vs $this" >&2; exit 1; }
  version="$this"
  dir="$work/$version/${platform//\//-}"
  mkdir -p "$dir"
  echo "Downloading $platform $version" >&2
  # The CDN can drop long transfers (curl exit 18), which --retry does not
  # cover. Resume from the partial file a few times before giving up.
  for attempt in 1 2 3 4 5 6; do
    curl -fL --proto '=https' --retry 3 -C - -o "$dir/$file" "$location" && break
    [[ $attempt -lt 6 ]] || { echo "Download failed for $platform" >&2; exit 1; }
    echo "Resuming $platform (attempt $((attempt + 1)))" >&2
    sleep 5
  done
  files+=("$platform=$file")
done

# Check Anthropic's signatures before anything leaves this machine.
mac="$work/$version/darwin-universal-dmg"/Claude-*.dmg
mount="$(mktemp -d)"
hdiutil attach -readonly -nobrowse -mountpoint "$mount" $mac >/dev/null
trap 'hdiutil detach "$mount" >/dev/null 2>&1 || true' EXIT
codesign --verify --deep --strict -R='anchor apple generic and identifier "com.anthropic.claudefordesktop" and certificate leaf[subject.OU] = "Q6L2SF6YDW"' "$mount/Claude.app"
spctl --assess --type execute "$mount/Claude.app"
hdiutil detach "$mount" >/dev/null
trap - EXIT
for arch in x64 arm64; do
  msix="$(ls "$work/$version/win32-$arch-msix"/Claude-*.msix)"
  manifest="$(unzip -p "$msix" AppxManifest.xml)"
  grep -q 'Name="Claude"' <<<"$manifest" && grep -q "ProcessorArchitecture=\"$arch\"" <<<"$manifest" &&
    grep -q 'Publisher="CN=&quot;Anthropic, PBC&quot;' <<<"$manifest" || { echo "Unexpected MSIX identity: $msix" >&2; exit 1; }
  # Windows verifies the Authenticode signature itself during installation.
done

python3 - "$work" "$version" "${files[@]}" <<'EOF'
import hashlib, json, os, sys
work, version, pairs = sys.argv[1], sys.argv[2], sys.argv[3:]
out = {"version": version, "files": {}, "sha256": {}}
for pair in pairs:
    platform, name = pair.split("=", 1)
    path = os.path.join(work, version, platform.replace("/", "-"), name)
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    out["files"][platform] = name
    out["sha256"][platform] = h.hexdigest()
with open(os.path.join(work, "latest.json"), "w") as f:
    json.dump(out, f, indent=2)
    f.write("\n")
EOF
cat "$work/latest.json"
[[ "$upload" == --upload ]] || { echo "Checked. Rerun with --upload to publish to R2 bucket $bucket." >&2; exit 0; }
for pair in "${files[@]}"; do
  platform="${pair%%=*}"; file="${pair#*=}"
  key="claude-desktop/$version/${platform//\//-}/$file"
  wrangler r2 object put "$bucket/$key" --remote --file "$work/$version/${platform//\//-}/$file"
done
# Publish the index last so clients never see a version before its files.
wrangler r2 object put "$bucket/claude-desktop/latest.json" --remote --file "$work/latest.json" --content-type 'application/json; charset=utf-8'
