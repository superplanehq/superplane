#!/usr/bin/env bash

set -euo pipefail

GO_VERSION=$1
ARCH=$(dpkg --print-architecture)

echo "Installing Go version: ${GO_VERSION} for architecture: ${ARCH}"

apt-get update
apt-get install -y curl ca-certificates

if [ "$ARCH" != "arm64" ]; then
  ARCH=amd64
fi

archive=$(mktemp "${TMPDIR:-/tmp}/go.tar.gz.XXXXXX")
trap 'rm -f "$archive"' EXIT

download_archive() {
  local attempt=0 status http_code seconds_left transfer_timeout resuming
  local max_attempts=5 retry_deadline=$((SECONDS + 240))
  while :; do
    seconds_left=$((retry_deadline - SECONDS))
    if ((seconds_left <= 0)); then
      break
    fi
    ((attempt += 1))
    transfer_timeout=$((seconds_left < 120 ? seconds_left : 120))
    resuming=0
    if [[ -s $archive ]]; then
      resuming=1
    fi
    status=0
    # Keep partial bytes between curl calls and stop stalled transfers early.
    http_code=$(curl --connect-timeout 15 --max-time "$transfer_timeout" --speed-limit 1 --speed-time 20 \
      --continue-at - --write-out '%{http_code}' -fsSL \
      -o "$archive" "https://go.dev/dl/go${GO_VERSION}.linux-${ARCH}.tar.gz") || status=$?

    # Curl can report HTTP 416 as success when it assumes the file is complete.
    if [[ $status == 33 || $status == 36 || $http_code == 416 ]]; then
      echo 'Server rejected the Go archive resume. Discard the partial archive.' >&2
      : > "$archive"
      # Give a rejected final resume one fresh request within the same deadline.
      if ((resuming && attempt == max_attempts)); then
        continue
      fi
    elif [[ $status == 0 ]]; then
      return 0
    fi

    if ((attempt >= max_attempts || SECONDS + 1 >= retry_deadline)); then
      break
    fi
    echo "Go archive download failed (attempt $attempt/$max_attempts). Retry in 1 second." >&2
    sleep 1
  done

  echo "Cannot download Go ${GO_VERSION} for ${ARCH} after $attempt attempts." >&2
  return 1
}

download_archive
if ! tar -tzf "$archive" go/bin/go >/dev/null; then
  echo "Invalid Go ${GO_VERSION} archive for ${ARCH}." >&2
  exit 1
fi
tar -C /usr/local -xzf "$archive"

apt-get clean
rm -rf /var/lib/apt/lists/* /var/cache/apt/archives/*
