#!/usr/bin/env bash

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TEST_DIR="$(mktemp -d)"
trap 'rm -rf "${TEST_DIR}"' EXIT

# Use a fake Fleet Manager binary in place of the installed binary.
sed "s|/usr/local/bin/fleet-manager|${TEST_DIR}/fleet-manager|g" \
  "${SCRIPT_DIR}/docker-entrypoint.sh" >"${TEST_DIR}/entrypoint"
cat >"${TEST_DIR}/fleet-manager" <<'EOF'
#!/bin/sh
if [ "${1:-}" = "sync-fleets" ]; then
  echo sync
  exit "${SYNC_STATUS}"
fi
echo start
EOF
chmod +x "${TEST_DIR}/fleet-manager"

status=0
output="$(SYNC_STATUS=42 sh "${TEST_DIR}/entrypoint")" || status=$?
if [ "${status}" -ne 42 ] || [ "${output}" != "sync" ]; then
  echo "Fleet Manager must exit with the synchronization failure before it starts." >&2
  exit 1
fi

output="$(SYNC_STATUS=0 sh "${TEST_DIR}/entrypoint")"
if [ "${output}" != $'sync\nstart' ]; then
  echo "Fleet Manager must start after successful synchronization." >&2
  exit 1
fi
