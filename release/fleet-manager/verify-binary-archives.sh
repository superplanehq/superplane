#!/usr/bin/env bash

set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "Usage: release/fleet-manager/verify-binary-archives.sh <release-directory> <version>" >&2
  exit 1
fi

RELEASE_DIR="$(cd "$1" && pwd)"
VERSION="$2"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
GO_VERSION="$(awk '/^go / {print $2}' "${REPO_ROOT}/go.mod")"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT

(cd "${RELEASE_DIR}" && sha256sum --check checksums.txt)

for target in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64; do
  asset="fleet-manager-${target}"
  archive="${asset}.tar.gz"
  if ! awk -v archive="${archive}" '$2 == archive { found = 1 } END { exit !found }' "${RELEASE_DIR}/checksums.txt"; then
    echo "Error: checksums.txt is missing ${archive}" >&2
    exit 1
  fi
  if [ "$(tar -tzf "${RELEASE_DIR}/${archive}")" != fleet-manager ]; then
    echo "Error: ${archive} must contain only fleet-manager" >&2
    exit 1
  fi
  mkdir "${TMP_DIR}/${target}"
  tar -xzf "${RELEASE_DIR}/${archive}" -C "${TMP_DIR}/${target}"
  binary="${TMP_DIR}/${target}/fleet-manager"
  if [ ! -f "${binary}" ] || [ -L "${binary}" ] || [ ! -x "${binary}" ]; then
    echo "Error: ${archive} must contain a Fleet Manager executable" >&2
    exit 1
  fi

  checksum="$(sha256sum "${binary}" | awk '{print $1}')"
  if ! jq -e --arg asset "${asset}" --arg checksum "${checksum}" '
    any(.files[]; .fileName == $asset and
        any(.checksums[]; .algorithm == "SHA256" and .checksumValue == $checksum))
  ' "${RELEASE_DIR}/fleet-manager.spdx.json" >/dev/null; then
    echo "Error: the SBOM does not list the binary from ${archive}" >&2
    exit 1
  fi
done

for architecture in amd64 arm64; do
  cpu="${architecture}"
  if [ "${architecture}" = amd64 ]; then
    cpu=x86_64
  fi
  binary="${TMP_DIR}/darwin-${architecture}/fleet-manager"
  format="$(file -b "${binary}")"
  if [[ "${format}" != "Mach-O 64-bit ${cpu} executable"* ]]; then
    echo "Error: darwin/${architecture} Fleet Manager has format ${format}" >&2
    exit 1
  fi
  if ! docker run --rm --volume "${TMP_DIR}:/inspect:ro" "golang:${GO_VERSION}-bookworm" \
    go version -m -json "/inspect/darwin-${architecture}/fleet-manager" |
    jq -e --arg architecture "${architecture}" '
      .Settings | map({key: .Key, value: .Value}) | from_entries |
      .GOOS == "darwin" and .GOARCH == $architecture and .CGO_ENABLED == "0"
    ' >/dev/null; then
    echo "Error: incorrect Go build metadata for darwin/${architecture} Fleet Manager" >&2
    exit 1
  fi
  # Go omits linker flags from build metadata with -trimpath.
  if ! strings -a "${binary}" | grep -Fx -- "${VERSION}" >/dev/null; then
    echo "Error: darwin/${architecture} Fleet Manager is missing version ${VERSION}" >&2
    exit 1
  fi
done

echo "Prepared Fleet Manager binary archives verified."
