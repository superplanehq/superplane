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

# Retry TLS handshake failures as well as connection timeouts.
# Leave time to start a retry after a full attempt timeout.
curl --retry 4 --retry-all-errors --retry-delay 1 --retry-max-time 240 \
  --connect-timeout 15 --max-time 120 -fsSL \
  -o go.tar.gz "https://go.dev/dl/go${GO_VERSION}.linux-${ARCH}.tar.gz"

tar -C /usr/local -xzf go.tar.gz
rm go.tar.gz

apt-get clean
rm -rf /var/lib/apt/lists/* /var/cache/apt/archives/*
