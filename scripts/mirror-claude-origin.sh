#!/bin/bash
# The runner holds at most one installer. A failed upload never moves the index.
set -euo pipefail
config="$1"
work="$RUNNER_TEMP/claude-mirror"
mkdir -p "$work"
case "$2" in
  download)
    python3 scripts/mirror-claude-origin.py "$work"
    ;;
  publish)
    go run ./scripts/claudeindex verify < "$work/latest.json"
    rsync --partial "$work/latest.json" origin:latest.json
    ssh -F "$config" origin promote
    curl -fsS --retry 3 --max-time 30 https://dl.nfcshare.cn/claude-desktop/latest.json | cmp - "$work/latest.json"
    ;;
  *) exit 2 ;;
esac
