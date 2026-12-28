#!/bin/bash
# Keep the private key and host pin out of the checkout and all logs.
set -euo pipefail
umask 077
auth="$(mktemp -d "$RUNNER_TEMP/claude-ssh.XXXXXX")"
trap 'rm -rf "$auth"' EXIT
printf '%s\n' "${CLOUD101_SSH_KEY:?}" > "$auth/key"
printf '%s\n' "${CLOUD101_KNOWN_HOSTS:?}" > "$auth/known_hosts"
cat > "$auth/config" <<CONFIG
Host origin
  HostName ${CLOUD101_HOST:?}
  User aibj-mirror
  IdentityFile "$auth/key"
  UserKnownHostsFile "$auth/known_hosts"
  GlobalKnownHostsFile /dev/null
  IdentitiesOnly yes
  StrictHostKeyChecking yes
  BatchMode yes
  LogLevel ERROR
  Compression no
  ConnectTimeout 20
  ServerAliveInterval 15
  ServerAliveCountMax 4
CONFIG
unset CLOUD101_SSH_KEY CLOUD101_KNOWN_HOSTS CLOUD101_HOST
export RSYNC_RSH="ssh -F $auth/config"
if [[ "$1" == benchmark ]]; then
  python3 - "$auth/config" <<'PY'
import subprocess, sys, time
size = 32 * 1024 * 1024
start = time.monotonic()
out = subprocess.check_output(["ssh","-F",sys.argv[1],"origin","benchmark"], input=bytes(size), timeout=240)
assert int(out) == size
seconds = time.monotonic() - start
print(f"Received 32 MiB in {seconds:.2f} seconds ({size*8/seconds/1e6:.2f} Mbit/s)")
PY
else
  bash scripts/mirror-claude-origin.sh "$auth/config" "$1"
fi
