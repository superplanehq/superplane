#!/bin/sh
set -eu

is_checksum_transport_failure() {
  # Go can read the checksum database directly or through a module proxy.
  # Retry only if every diagnostic other than download progress is retryable.
  awk '
    /^go: downloading / || /^[[:space:]]*$/ { next }
    /reading https?:\/\/(sum\.golang\.org\/|[^[:space:]]+\/sumdb\/sum\.golang\.org\/)(lookup|tile)\/[^[:space:]]+: / &&
    /: (stream error: stream ID [0-9]+; INTERNAL_ERROR; received from peer|unexpected EOF|.*: (connection reset by peer|i\/o timeout))$/ {
      retryable = 1
      next
    }
    { exit 1 }
    END { if (!retryable) exit 1 }
  ' "$1"
}

for tool do :; done # The final argument is the versioned tool package.
diagnostics=$(mktemp)
trap 'rm -f "$diagnostics"' EXIT

attempt=1
delay=1
while :; do
  status=0
  go install "$@" 2>"$diagnostics" || status=$?
  cat "$diagnostics" >&2
  [ "$status" -ne 0 ] || exit 0
  is_checksum_transport_failure "$diagnostics" || exit "$status"

  if [ "$attempt" -eq 3 ]; then
    echo "go install $tool failed after 3 attempts: checksum database transport error." >&2
    exit "$status"
  fi
  echo "go install $tool: checksum database transport error (attempt $attempt/3). Retry in ${delay}s." >&2
  sleep "$delay"
  attempt=$((attempt + 1))
  delay=$((delay * 2))
done
