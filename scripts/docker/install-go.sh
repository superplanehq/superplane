#!/bin/sh

set -e
set -o pipefail

GO_VERSION=$1
ARCH=$(dpkg --print-architecture)

echo "Installing Go version: ${GO_VERSION} for architecture: ${ARCH}"

apt-get update
apt-get install -y curl ca-certificates

if [ "$ARCH" != "arm64" ]; then
  ARCH=amd64
fi

# Leave time for a retry after a full 120-second attempt. Curl can finish an
# attempt after the retry window ends, so cap the entire download separately.
archive_url="https://go.dev/dl/go${GO_VERSION}.linux-${ARCH}.tar.gz"
trap 'rm -f go.tar.gz' EXIT
timeout --kill-after=5s 300s curl --retry 4 --retry-all-errors --retry-delay 1 --retry-max-time 180 \
  --connect-timeout 15 --max-time 120 -fsSL \
  -o go.tar.gz "$archive_url" || {
    status=$?
    echo "Go archive download failed (exit $status): $archive_url" >&2
    exit "$status"
  }

tar -C /usr/local -xzf go.tar.gz

apt-get clean
rm -rf /var/lib/apt/lists/* /var/cache/apt/archives/*
