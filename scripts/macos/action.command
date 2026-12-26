#!/bin/bash
set -eu
cd "$(dirname "$0")"
action="$(basename "$0" .command)"
case "$action" in connect|test|undo|claude-desktop-connect|claude-desktop-test|claude-desktop-undo) ;; *) exit 2;; esac
# When Finder keeps the bundle beside its offline media, prefer that local image.
if [[ -f ../../../media/Codex.dmg ]]; then
    export AIBJ_CODEX_OFFLINE_DMG="$(cd ../../../media && pwd -P)/Codex.dmg"
fi
exec ./install-macos.command "$action"
