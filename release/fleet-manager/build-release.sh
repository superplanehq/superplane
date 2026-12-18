#!/usr/bin/env bash

set -euo pipefail
IFS=$'\n\t'

if [ "$#" -ne 2 ]; then
  echo "Usage: release/fleet-manager/build-release.sh <version> <git-sha>" >&2
  exit 1
fi

VERSION="$1"
GIT_SHA="$2"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
OUTPUT_DIR="${FLEET_MANAGER_RELEASE_OUTPUT_DIR:-${REPO_ROOT}/build/fleet-manager/${VERSION}}"
STAGING_DIR="${OUTPUT_DIR}/.staging"
ARCHITECTURES=(amd64 arm64)

node "${REPO_ROOT}/release/component-release.js" validate-version "${VERSION}" >/dev/null
if [[ ! "${GIT_SHA}" =~ ^[0-9a-f]{40}$ ]]; then
  echo "Error: git-sha must be a full lowercase 40-character commit SHA" >&2
  exit 1
fi
if [ "$(git -C "${REPO_ROOT}" rev-parse HEAD)" != "${GIT_SHA}" ]; then
  echo "Error: checked-out commit does not match ${GIT_SHA}" >&2
  exit 1
fi

# shellcheck source=../lib/image-build-prerequisites.sh
source "${REPO_ROOT}/release/lib/image-build-prerequisites.sh"
# shellcheck source=../lib/image-build-cache.sh
source "${REPO_ROOT}/release/lib/image-build-cache.sh"
require_docker_buildx

rm -rf "${OUTPUT_DIR}"
mkdir -p "${STAGING_DIR}/sbom-input"
trap 'rm -rf "${STAGING_DIR}"' EXIT

cd "${REPO_ROOT}"
release_buildkit_cache_args fleet-manager
bash "${REPO_ROOT}/release/fleet-manager-chart/test-chart.sh"
helm package "${REPO_ROOT}/release/fleet-manager-chart/helm" \
  --version "${VERSION#v}" \
  --app-version "${VERSION}" \
  --destination "${OUTPUT_DIR}" >/dev/null
CHART_ARCHIVE="fleet-manager-chart-${VERSION#v}.tgz"
test "$(helm show chart "${OUTPUT_DIR}/${CHART_ARCHIVE}" | awk '$1 == "version:" {print $2}')" = "${VERSION#v}"
test "$(helm show chart "${OUTPUT_DIR}/${CHART_ARCHIVE}" | awk '$1 == "appVersion:" {print $2}')" = "${VERSION}"

cp "${SCRIPT_DIR}/install.sh" "${STAGING_DIR}/sbom-input/install.sh"
archives=()
package_binary() {
  local target="$1"
  local binary_dir="$2"
  local asset="fleet-manager-${target}"

  chmod 0755 "${binary_dir}/fleet-manager"
  cp "${binary_dir}/fleet-manager" "${STAGING_DIR}/sbom-input/${asset}"
  local members=(fleet-manager)
  if [[ ${target} == linux-* ]]; then
    install -m 0755 "${SCRIPT_DIR}/install.sh" "${binary_dir}/install.sh"
    members+=(install.sh)
  fi
  tar -C "${binary_dir}" -czf "${OUTPUT_DIR}/${asset}.tar.gz" "${members[@]}"
  archives+=("${asset}.tar.gz")
}

for architecture in "${ARCHITECTURES[@]}"; do
  architecture_dir="${STAGING_DIR}/linux-${architecture}"
  image="superplane-fleet-manager-release:${VERSION#v}-${architecture}"
  mkdir -p "${architecture_dir}"

  docker buildx build \
    --platform "linux/${architecture}" \
    --progress=plain \
    --provenance=false \
    "${buildkit_cache_from[@]}" \
    --build-arg "FLEET_MANAGER_VERSION=${VERSION}" \
    --build-arg "SOURCE_REVISION=${GIT_SHA}" \
    --target runtime \
    --load \
    --tag "${image}" \
    -f release/fleet-manager/Dockerfile \
    .

  container="$(docker create "${image}")"
  docker cp "${container}:/usr/local/bin/fleet-manager" "${architecture_dir}/fleet-manager"
  docker rm "${container}" >/dev/null

  reported_version="$(docker run --rm --platform "linux/${architecture}" "${image}" --version)"
  if [ "${reported_version}" != "fleet-manager ${VERSION}" ]; then
    echo "Error: linux/${architecture} Fleet Manager reported ${reported_version}" >&2
    exit 1
  fi

  package_binary "linux-${architecture}" "${architecture_dir}"
done

for architecture in "${ARCHITECTURES[@]}"; do
  architecture_dir="${STAGING_DIR}/darwin-${architecture}"
  docker buildx build \
    --progress=plain \
    --provenance=false \
    "${buildkit_cache_from[@]}" \
    --build-arg TARGETOS=darwin \
    --build-arg "TARGETARCH=${architecture}" \
    --build-arg "FLEET_MANAGER_VERSION=${VERSION}" \
    --target artifact \
    --output "type=local,dest=${architecture_dir}" \
    -f release/fleet-manager/Dockerfile \
    .

  package_binary "darwin-${architecture}" "${architecture_dir}"
done

bash "${REPO_ROOT}/release/generate-component-sbom.sh" \
  fleet-manager \
  "${STAGING_DIR}/sbom-input" \
  "${OUTPUT_DIR}/fleet-manager.spdx.json"

(
  cd "${OUTPUT_DIR}"
  artifacts=(
    "${archives[@]}"
    fleet-manager.spdx.json
    "${CHART_ARCHIVE}"
  )
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "${artifacts[@]}" >checksums.txt
  else
    shasum -a 256 "${artifacts[@]}" >checksums.txt
  fi
)

docker buildx build \
  --platform linux/amd64,linux/arm64 \
  --progress=plain \
  --provenance=mode=max \
  "${buildkit_cache_from[@]}" \
  --build-arg "FLEET_MANAGER_VERSION=${VERSION}" \
  --build-arg "SOURCE_REVISION=${GIT_SHA}" \
  --target runtime \
  --output "type=oci,dest=${OUTPUT_DIR}/fleet-manager.oci.tar" \
  -f release/fleet-manager/Dockerfile \
  .

bash "${SCRIPT_DIR}/verify-oci-archive.sh" \
  "${OUTPUT_DIR}/fleet-manager.oci.tar" \
  "${VERSION}" \
  "${GIT_SHA}"

# Export once. Both image targets use the same Linux build stage.
docker buildx build \
  --platform linux/amd64,linux/arm64 \
  --progress=plain \
  --provenance=mode=max \
  "${buildkit_cache_from[@]}" "${buildkit_cache_to[@]}" \
  --build-arg "FLEET_MANAGER_VERSION=${VERSION}" \
  --build-arg "SOURCE_REVISION=${GIT_SHA}" \
  --target docker \
  --output "type=oci,dest=${OUTPUT_DIR}/fleet-manager-docker.oci.tar" \
  -f release/fleet-manager/Dockerfile \
  .

bash "${SCRIPT_DIR}/verify-oci-archive.sh" \
  "${OUTPUT_DIR}/fleet-manager-docker.oci.tar" \
  "${VERSION}" \
  "${GIT_SHA}"

rm -rf "${STAGING_DIR}"
trap - EXIT

echo "Fleet Manager release ${VERSION} is ready in ${OUTPUT_DIR}."
