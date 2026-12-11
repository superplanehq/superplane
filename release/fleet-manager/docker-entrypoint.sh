#!/bin/sh

set -eu

if [ "${1:-}" = "sync-fleets" ] || [ "${1:-}" = "--version" ] || [ "${1:-}" = "--help" ]; then
  exec /usr/local/bin/fleet-manager "$@"
fi

if ! /usr/local/bin/fleet-manager sync-fleets; then
  echo "Warning: Fleet synchronization failed. Starting Fleet Manager." >&2
fi
exec /usr/local/bin/fleet-manager "$@"
