#!/usr/bin/env bash

set -euo pipefail

source release/lib/build-cache.sh
source release/lib/image-build-prerequisites.sh

codegen_dir="$release_cache_dir/codegen"
generator_archive="$release_cache_dir/openapi-image.tar.gz"
generated_paths=(pkg/protos pkg/openapi_client web_src/src/api-client api/swagger/superplane.swagger.json)

input_digest() {
  # Git's index records both the paths and the content hashes of release inputs.
  git ls-files --stage -z -- "$@" | sha256sum | cut -d' ' -f1
}

codegen_key() {
  echo "release-codegen-v1-$(input_digest protos 'scripts/protoc*.sh' Dockerfile scripts/docker Makefile \
    web_src/openapi-ts.config.ts web_src/package.json web_src/package-lock.json \
    '*prettier*' '*editorconfig')"
}

native_platform() {
  docker version --format '{{.Server.Os}}/{{.Server.Arch}}'
}

setup_native_keys() {
  platform="$(native_platform)" || return 1
  platform_key="${platform//\//-}"
  npm_key="release-npm-v1-${platform_key}-$(input_digest web_src/package-lock.json)"
  generator_image="$(make -s release.cache.openapi-image)" || return 1
  image_key="release-openapi-image-v1-${platform_key}-$(printf '%s' "$generator_image" | sha256sum | cut -d' ' -f1)"
}

buildkit_key() {
  local target="$1" digest
  case "$target" in
    runner-local)
      digest="$(input_digest go.mod go.sum release/runner/Dockerfile release/cursor-login/package.json \
        release/cursor-login/package-lock.json scripts/check-cursor-sdk.cjs \
        release/runner/packer/aws/scripts/install-{media-tools,yt-dlp}.sh)"
      target+=-amd64-arm64
      ;;
    fleet-runtime|fleet-docker)
      digest="$(input_digest go.mod go.sum release/fleet-manager/Dockerfile release/fleet-manager/docker-entrypoint.sh)"
      target+=-amd64-arm64
      ;;
    superplane-amd64|superplane-arm64)
      digest="$(input_digest Dockerfile scripts/docker go.mod go.sum web_src/package-lock.json \
        release/cursor-login/package.json release/cursor-login/package-lock.json docker-entrypoint.sh)"
      ;;
    *) echo "Unknown release image cache target: $target" >&2; return 1 ;;
  esac
  echo "release-buildkit-v1-${target}-${digest}"
}

restore_cache() {
  if ! CACHE_FAIL_ON_ERROR=true cache restore "$1"; then
    echo "Could not restore cache: $1" >&2
    return 1
  fi
}

restore_exact_cache() {
  # Semaphore treats the key as a regex when the literal key is absent.
  restore_cache "^${1}$"
}

store_cache() {
  local key="$1" path="$2" bytes free
  if CACHE_FAIL_ON_ERROR=true cache has_key "$key"; then
    echo "Cache already exists: $key"
    return
  fi
  bytes="$(du -sb "$path" | cut -f1)" || return 1
  echo "Cache size before transfer: $bytes bytes ($key)"
  free="$(CACHE_FAIL_ON_ERROR=true cache usage 2>&1 | sed -nE 's/.*FREE SPACE: ([0-9]+(\.[0-9]+)?[KMGTPE]?|\(unlimited\)).*/\1/p')" || free=""
  if [[ $free != '(unlimited)' ]]; then
    # Keep existing project caches. Allow for rounded usage and archive overhead.
    free="$(numfmt --from=iec "$free" 2>/dev/null)" || free=0
    if (( bytes + 64 * 1024 * 1024 > free )); then
      echo "Skip cache store: insufficient or unknown free Semaphore cache space ($key)"
      return
    fi
  fi
  if ! CACHE_FAIL_ON_ERROR=true cache store "$key" "$path"; then
    echo "Could not store cache: $key" >&2
  fi
}

codegen_manifest() (
  cd "$1" || exit 1
  if generated_release_build_inputs_missing || [[ ! -s pkg/openapi_client/client.go ]]; then
    exit 1
  fi
  [[ -z "$(find "${generated_paths[@]}" ! -type f ! -type d -print)" ]] || exit 1
  printf '%s\n' "$2"
  find "${generated_paths[@]}" -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum
)

install_codegen() {
  local manifest checkout="$PWD"
  manifest="$(codegen_manifest "$codegen_dir" "$1")" || return 1
  printf '%s\n' "$manifest" | cmp -s - "$codegen_dir/manifest" || return 1
  rm -rf -- "${generated_paths[@]:0:3}" || return 1
  (cd "$codegen_dir" && cp -R --parents -- "${generated_paths[@]}" "$checkout")
}

generator_image_is_native() {
  [[ $(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$generator_image" 2>/dev/null) == "$platform" ]]
}

setup_go_keys() {
  local go_sum go_version
  go_sum="$(checksum go.sum)" || return 1
  go_version="$(awk '/^go / {print $2}' go.mod)" || return 1
  go_mod_key="go-mod-${go_sum}"
  go_build_fallback="go-build-${go_version}"
  go_build_key="${go_build_fallback}-${go_sum}"
}

restore_setup() {
  local key
  mkdir -p tmp/go tmp/go-build "$release_cache_dir/npm"
  setup_go_keys
  restore_cache "${go_mod_key},go-mod" || true
  restore_cache "${go_build_key},${go_build_fallback}" || true

  if setup_native_keys; then
    restore_exact_cache "$npm_key" || true
  fi

  key="$(codegen_key)"
  rm -f "$release_cache_dir/"{codegen-hit,codegen-generated} "$generator_archive"
  rm -rf "$codegen_dir"
  if restore_exact_cache "$key" && [[ -d "$codegen_dir" ]]; then
    if install_codegen "$key"; then
      touch "$release_cache_dir/codegen-hit"
      echo "Generated API cache hit: $key"
      return
    fi
    echo "Generated API cache is incomplete or invalid: $key"
  fi
  echo "Generated API cache miss: $key"

  if [[ -n ${image_key:-} ]] && ! generator_image_is_native; then
    if restore_exact_cache "$image_key" && [[ -f "$generator_archive" ]]; then
      if docker image load --input "$generator_archive" && generator_image_is_native; then
        echo "Loaded cached OpenAPI generator: $generator_image ($platform)"
        return
      fi
      echo "OpenAPI generator archive is invalid: $image_key"
    fi
    rm -f "$generator_archive"
    echo "OpenAPI generator cache miss: $image_key"
  fi
}

generate() {
  if [[ -f "$release_cache_dir/codegen-hit" ]]; then
    echo "Use cached generated API files"
    return
  fi
  make pb.gen OPENAPI_GENERATOR_PLATFORM="$(native_platform)"
  mkdir -p "$release_cache_dir"
  touch "$release_cache_dir/codegen-generated"
}

store_go_caches() {
  setup_go_keys || return 1
  store_cache "$go_mod_key" tmp/go || echo "Could not store Go module cache" >&2
  store_cache "$go_build_key" tmp/go-build || echo "Could not store Go build cache" >&2
}

store_generated_api() {
  [[ -f "$release_cache_dir/codegen-generated" ]] || return 0
  rm -rf "$codegen_dir"
  mkdir -p "$codegen_dir" &&
    cp -R --parents -- "${generated_paths[@]}" "$codegen_dir" &&
    codegen_manifest "$codegen_dir" "$(codegen_key)" >"$codegen_dir/manifest" &&
    store_cache "$(codegen_key)" "$codegen_dir"
}

store_native_setup() {
  setup_native_keys || return 1
  local npm_data="$release_cache_dir/npm/_cacache"
  if [[ -d "$npm_data" ]]; then
    store_cache "$npm_key" "$npm_data" || echo "Could not store npm package data" >&2
  fi
  if [[ -f "$release_cache_dir/codegen-generated" && ! -f "$generator_archive" ]] && generator_image_is_native; then
    docker image save "$generator_image" | gzip -1 >"$generator_archive" &&
      store_cache "$image_key" "$generator_archive"
  fi
}

valid_buildkit_export() (
  cd "$1" || exit 1
  local manifest descriptors digest
  manifest="$(jq -er '.manifests[0].digest' index.json)" || exit 1
  [[ $manifest =~ ^sha256:[a-f0-9]{64}$ ]] || exit 1
  descriptors="$(jq -er 'select(.config.mediaType == "application/vnd.buildkit.cacheconfig.v0" and (.layers | length) > 0) | .config.digest, .layers[].digest' \
    "blobs/sha256/${manifest#sha256:}")" || exit 1
  while IFS= read -r digest; do
    [[ $digest =~ ^sha256:[a-f0-9]{64}$ ]] || exit 1
    printf '%s  blobs/sha256/%s\n' "${digest#sha256:}" "${digest#sha256:}"
  done <<<"$manifest"$'\n'"$descriptors" | sha256sum --check --status
)

restore_buildkit() {
  local target="$1" key directory="$release_cache_dir/buildkit/$1"
  key="$(buildkit_key "$target")"
  mkdir -p "$directory"
  rm -f "$directory/hit"
  rm -rf "$directory/restore" "$directory/export"
  if restore_exact_cache "$key" && [[ -d "$directory/restore" ]]; then
    if valid_buildkit_export "$directory/restore"; then
      touch "$directory/hit"
      echo "BuildKit cache hit: $key"
      return
    fi
    echo "BuildKit cache is incomplete or invalid: $key"
  fi
  rm -rf "$directory/restore"
  echo "BuildKit cache miss: $key"
}

store_buildkit() {
  local target="$1" directory="$release_cache_dir/buildkit/$1"
  [[ ! -f "$directory/hit" ]] || return 0
  if [[ ! -d "$directory/export" ]] || ! valid_buildkit_export "$directory/export"; then
    echo "Skip cache store: no complete BuildKit export for $target"
    return
  fi
  mv "$directory/export" "$directory/restore" &&
    store_cache "$(buildkit_key "$target")" "$directory/restore"
}

case "${1:-}" in
  restore)
    shift
    restore_setup
    for target in "$@"; do restore_buildkit "$target"; done
    ;;
  generate)
    generate
    ;;
  store)
    if [[ ${SEMAPHORE_GIT_BRANCH:-} != main ]]; then
      echo "Branch is not main; skip release cache stores."
      exit 0
    fi
    case "${2:-}" in
      all)
        store_go_caches || echo "Could not determine Go cache keys" >&2
        store_generated_api || echo "Could not store generated API files" >&2
        store_native_setup || echo "Could not store native setup caches" >&2
        ;;
      native) store_native_setup || echo "Could not store native setup caches" >&2 ;;
      images) ;;
      *) echo "Unknown release cache writer: ${2:-}" >&2; exit 1 ;;
    esac
    shift 2
    for target in "$@"; do store_buildkit "$target" || echo "Could not store BuildKit cache for $target" >&2; done
    ;;
  *) echo "Usage: $0 restore [image targets...] | generate | store {all|native|images} [image targets...]" >&2; exit 1 ;;
esac
