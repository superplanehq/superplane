#!/usr/bin/env bash

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
GO_VERSION="$(awk '/^go / {print $2}' "${REPO_ROOT}/go.mod")"
WORK_DIR="$(mktemp -d)"
trap 'rm -rf "${WORK_DIR}"' EXIT
VERSION=v1.2.3
RELEASE_DIR="${WORK_DIR}/release"
SBOM_INPUT="${WORK_DIR}/sbom-input"
SBOM="${RELEASE_DIR}/fleet-manager.spdx.json"
TARGETS=(linux-amd64 linux-arm64 darwin-amd64 darwin-arm64)

mkdir -p "${RELEASE_DIR}" "${SBOM_INPUT}"
cat >"${WORK_DIR}/main.go" <<'EOF'
package main

var Version = "dev"

func main() {
	println(Version)
}
EOF

docker run --rm --user "$(id -u):$(id -g)" \
  --env GOCACHE=/tmp/go-build --env "VERSION=${VERSION}" \
  --volume "${WORK_DIR}:/work" --workdir /work \
  "golang:${GO_VERSION}-bookworm" bash -euc '
    for target in "$@"; do
      GOOS="${target%-*}" GOARCH="${target#*-}" CGO_ENABLED=0 \
        go build -trimpath -ldflags="-s -w -X main.Version=${VERSION}" \
        -o "sbom-input/fleet-manager-${target}" main.go
    done
    GOOS=darwin GOARCH=amd64 CGO_ENABLED=1 \
      go build -trimpath -ldflags="-s -w -X main.Version=${VERSION}" \
      -o fleet-manager-cgo main.go
  ' bash "${TARGETS[@]}"

package_binary() {
  local target="$1"
  local binary="$2"
  cp "${binary}" "${WORK_DIR}/fleet-manager"
  local members=(fleet-manager)
  if [[ ${target} == linux-* ]]; then
    members+=(install.sh)
  fi
  tar -C "${WORK_DIR}" -czf "${RELEASE_DIR}/fleet-manager-${target}.tar.gz" "${members[@]}"
}

write_checksums() {
  (cd "${RELEASE_DIR}" && sha256sum fleet-manager-*.tar.gz fleet-manager.spdx.json >checksums.txt)
}

generate_sbom() {
  bash "${REPO_ROOT}/release/generate-component-sbom.sh" fleet-manager "${SBOM_INPUT}" "${SBOM}"
}

verify_archives() {
  bash "${SCRIPT_DIR}/verify-binary-archives.sh" "${RELEASE_DIR}" "$1"
}

expect_rejection() {
  local expected_error="$1"
  local version="${2:-${VERSION}}"
  local output
  if output="$(verify_archives "${version}" 2>&1)"; then
    echo "Expected the verifier to reject the release with: ${expected_error}" >&2
    exit 1
  fi
  if ! grep -Fq -- "${expected_error}" <<<"${output}"; then
    printf 'Expected: %s\nVerifier output:\n%s\n' "${expected_error}" "${output}" >&2
    exit 1
  fi
}

cp "${SCRIPT_DIR}/install.sh" "${WORK_DIR}/install.sh"
for target in "${TARGETS[@]}"; do
  package_binary "${target}" "${SBOM_INPUT}/fleet-manager-${target}"
done
generate_sbom
write_checksums
verify_archives "${VERSION}"

cp "${SBOM_INPUT}/fleet-manager-linux-amd64" "${WORK_DIR}/changed-binary"
printf 'changed' >>"${WORK_DIR}/changed-binary"
package_binary linux-amd64 "${WORK_DIR}/changed-binary"
expect_rejection 'fleet-manager-linux-amd64.tar.gz: FAILED'

# Refresh the archive checksum so the verifier reaches the binary checksum in the SBOM.
write_checksums
expect_rejection 'the SBOM does not list the binary from fleet-manager-linux-amd64.tar.gz'
package_binary linux-amd64 "${SBOM_INPUT}/fleet-manager-linux-amd64"

cp "${SBOM}" "${WORK_DIR}/original.spdx.json"
jq 'del(.files[] | select(.fileName == "fleet-manager-darwin-arm64"))' "${WORK_DIR}/original.spdx.json" >"${SBOM}"
write_checksums
expect_rejection 'the SBOM does not list the binary from fleet-manager-darwin-arm64.tar.gz'
mv "${WORK_DIR}/original.spdx.json" "${SBOM}"
write_checksums

expect_rejection 'darwin/amd64 Fleet Manager is missing version v9.9.9' v9.9.9

cp "${WORK_DIR}/fleet-manager-cgo" "${SBOM_INPUT}/fleet-manager-darwin-amd64"
package_binary darwin-amd64 "${SBOM_INPUT}/fleet-manager-darwin-amd64"
generate_sbom
write_checksums
expect_rejection 'incorrect Go build metadata for darwin/amd64 Fleet Manager'

echo "Fleet Manager binary archive tests passed."
