#!/bin/bash
set -euo pipefail
umask 077
cd "$(dirname "$0")"
bundle="$(pwd -P)"
mode=connect
case "${1:-}" in connect|detect|test|undo|claude-*) mode="$1"; shift;; esac
case "$mode" in connect|detect|test|undo|claude-*) ;; *) echo "Usage: $0 [connect|detect|test|undo|claude-desktop-connect|claude-desktop-detect|claude-desktop-test|claude-desktop-undo]" >&2; exit 2;; esac
[[ "$(uname -s)" == Darwin ]] || { echo 'Requires macOS.' >&2; exit 1; }
if [[ "$(uname -m)" == arm64 ]]; then arch=arm64; else arch=amd64; fi
source_helper="bin/aibj-connect-$arch"
actual="$(shasum -a 256 "$source_helper" | awk '{print $1}')"
expected="$(awk -v name="$source_helper" '$2 == name {print $1}' SHA256SUMS)"
[[ "$actual" == "$expected" ]] || { echo 'Helper checksum mismatch.' >&2; exit 1; }
helper="$HOME/Library/Application Support/AIBJ/CodexConnect/bin/aibj-connect"
install_helper() {
  mkdir -p "$(dirname "$helper")"
  local stage
  stage="$(mktemp "$(dirname "$helper")/.helper.XXXXXX")"
  /usr/bin/install -m 700 "$source_helper" "$stage"
  mv -f "$stage" "$helper"
}
if [[ "$mode" == claude-connect || "$mode" == claude-desktop-connect ]]; then
  # Claude calls the per-user helper copy for its credential.
  install_helper
  exec "$helper" "$mode" "$@"
fi
if [[ "$mode" != connect ]]; then exec "$source_helper" "$mode" "$@"; fi
status="$("$source_helper" detect "$@")"
case "$status" in
  configured|ready) ;;
  manual|repair)
    [[ -t 0 && -t 2 ]] || exit 1
    for arg in "$@"; do
      case "$arg" in --yes|-yes|--yes=true|-yes=true) exit 1;; esac
    done
    read -r -p '是否安装当前版本的凭据助手，并继续备份、切换或修复提供方？原登录凭据将保留。 [y/N] ' answer
    [[ "$answer" == [yY] ]] || { echo '已取消，保留原配置和助手。' >&2; exit 1; }
    set -- "$@" -reconfigure ;;
  conflict) exit 1 ;;
  *) echo 'Unexpected config check result.' >&2; exit 1 ;;
esac
verify() {
  /usr/bin/codesign --verify --deep --strict -R='anchor apple generic and identifier "com.openai.codex" and certificate leaf[subject.OU] = "2DC432GLL2"' "$1" &&
  /usr/sbin/spctl --assess --type execute "$1"
}
app=""
for path in "/Applications/ChatGPT.app" "/Applications/Codex.app" "$HOME/Applications/ChatGPT.app" "$HOME/Applications/Codex.app"; do
  if [[ -d "$path" ]] && verify "$path"; then app="$path"; break; fi
done
if [[ -z "$app" ]]; then
  if [[ -n "${AIBJ_CODEX_OFFLINE_DMG+x}" ]]; then
    [[ "$AIBJ_CODEX_OFFLINE_DMG" == /* && -f "$AIBJ_CODEX_OFFLINE_DMG" && -r "$AIBJ_CODEX_OFFLINE_DMG" ]] ||
      { echo 'AIBJ_CODEX_OFFLINE_DMG must point to a readable DMG using an absolute path.' >&2; exit 2; }
  fi
  downloaded=0
  image="${AIBJ_CODEX_OFFLINE_DMG:-$bundle/media/Codex.dmg}"
  if [[ -f "$image" ]]; then
    tmp="$(mktemp -d)"
  else
    mkdir -p "$HOME/Library/Caches"
    tmp="$(mktemp -d "$HOME/Library/Caches/aibj-chatgpt-XXXXXXXX")"
  fi
  mounted=0
  cleanup() {
    if [[ "$mounted" = 1 ]]; then /usr/bin/hdiutil detach "$tmp/mount" >/dev/null || return; fi
    rm -rf "$tmp"
  }
  trap cleanup EXIT
  if [[ ! -f "$image" ]]; then
    downloaded=1
    image="$tmp/Codex.dmg"
    "$source_helper" download-desktop "$tmp" ||
      { echo '重新运行助手可尝试续传，也可以把官方 Codex.dmg 放进 media/ 后重试。' >&2; exit 1; }
  fi
  mkdir "$tmp/mount"
  /usr/bin/hdiutil attach -readonly -nobrowse -mountpoint "$tmp/mount" "$image" >/dev/null
  mounted=1
  for path in "$tmp/mount/"*.app; do
    if [[ -d "$path" && ! -L "$path" ]] && verify "$path"; then
      exe="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleExecutable' "$path/Contents/Info.plist")"
      /usr/bin/lipo "$path/Contents/MacOS/$exe" -verify_arch "$(uname -m)" || { echo 'Original client does not support this CPU.' >&2; exit 1; }
      dest="$HOME/Applications/$(basename "$path")"
      [[ ! -e "$dest" ]] || { echo "Existing destination left intact: $dest" >&2; exit 1; }
      mkdir -p "$HOME/Applications"
      container="$(mktemp -d "$HOME/Applications/.aibj.XXXXXX")"
      /usr/bin/ditto "$path" "$container/$(basename "$path")"
      verify "$container/$(basename "$path")"
      mv "$container/$(basename "$path")" "$dest"
      rmdir "$container"
      app="$dest"; break
    fi
  done
  [[ -n "$app" ]] || { echo 'No verified OpenAI Codex desktop app in disk image.' >&2; exit 1; }
  if /usr/bin/hdiutil detach "$tmp/mount" >/dev/null; then
    mounted=0
    if [[ "$downloaded" = 1 ]]; then
      for arg in "$@"; do
        case "$arg" in --yes|-yes|--yes=true|-yes=true) downloaded=0;; esac
      done
      if [[ "$downloaded" = 1 ]]; then
        "$source_helper" cleanup-desktop "$tmp" || echo '未能清理安装包，将继续配置。' >&2
      fi
    fi
    cleanup
    trap - EXIT
  fi
fi
if [[ "$status" == configured ]]; then
  echo '请完全退出并重新打开 ChatGPT，在新 Codex 对话中核对提供方和模型。'
  exit 0
fi
install_helper
AIBJ_CHATGPT_APP="$app" "$helper" connect-wrapper "$@" || {
  rc=$?
  [[ "$rc" == 10 ]] || exit "$rc"
}
