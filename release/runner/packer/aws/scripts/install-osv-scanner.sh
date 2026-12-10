#!/usr/bin/env bash
set -euo pipefail

version=v2.7.0
case "$(uname -m)" in
  x86_64) arch=amd64; digest=160c6253e2922e9e0a6a9771c5c4c40a4b3c6090b34a3cdd5e80c96cc2e4218b ;;
  aarch64|arm64) arch=arm64; digest=4061ef4c021ed3c47f203b818f337e351336cc5cd67c0274fc36bd1dfc728dd7 ;;
  *) echo 'Unsupported runner architecture.' >&2; exit 1 ;;
esac
binary=$(mktemp)
trap 'rm -f "$binary"' EXIT
curl -fsSL --retry 3 "https://github.com/google/osv-scanner/releases/download/$version/osv-scanner_linux_$arch" -o "$binary"
printf '%s  %s\n' "$digest" "$binary" | sha256sum --check
install -m 0755 "$binary" /usr/local/bin/osv-scanner
/usr/local/bin/osv-scanner --version
