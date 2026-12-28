#!/usr/bin/env bash

set -euo pipefail

staging_dir=/tmp/superplane-cursor-sdk
sdk_dir=/opt/cursor-sdk
trap 'rm -rf "${staging_dir}"' EXIT

install -d -m 0755 "${sdk_dir}"
install -m 0644 "${staging_dir}/package.json" "${staging_dir}/package-lock.json" "${sdk_dir}/"
npm ci --prefix "${sdk_dir}" --omit=dev --include=optional --ignore-scripts --no-audit --no-fund \
  --cache "${staging_dir}/npm-cache"
install -m 0755 "${staging_dir}/check-cursor-sdk.cjs" /usr/local/bin/check-cursor-sdk
sudo -H -u ubuntu /usr/local/bin/check-cursor-sdk
