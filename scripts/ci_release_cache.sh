#!/usr/bin/env bash

set -euo pipefail

action="${1:?Specify restore or store}"
component="${2:-}"
cache_dir=tmp/release-cache
arch="$(uname -m)"

# swagger-ui.html is tracked. Cache only the generated spec in api/.
generated_paths=(pkg/protos pkg/openapi_client web_src/src/api-client api/swagger/superplane.swagger.json)

input_checksum() {
  # Hash committed inputs, even if setup later changes a lockfile in the job.
  git ls-tree -r HEAD -- "$@" | sha256sum | cut -d ' ' -f 1
}

set_cache_keys() {
  npm_key="release-npm-${arch}-$(input_checksum web_src/package-lock.json)"
  generated_key="release-generated-$(input_checksum protos Makefile Dockerfile go.mod scripts/protoc*.sh \
    scripts/docker/install-{go,nodejs,protoc}.sh web_src/package{,-lock}.json web_src/openapi-ts.config.ts)"
  generator_image="$(make -s openapi.generator.image)"
  generator_key="release-generator-${arch}-$(printf '%s' "$generator_image" | sha256sum | cut -d ' ' -f 1)"
  case "$component" in
    '') ;;
    runner)
      buildkit_key="release-buildkit-runner-${arch}-$(input_checksum go.mod go.sum release/runner/Dockerfile \
        release/runner/packer/aws/scripts/install-{media-tools,yt-dlp}.sh release/cursor-login scripts/check-cursor-sdk.cjs)"
      ;;
    fleet-manager)
      buildkit_key="release-buildkit-fleet-manager-${arch}-$(input_checksum go.mod go.sum release/fleet-manager/Dockerfile \
        release/fleet-manager/docker-entrypoint.sh)"
      ;;
    superplane)
      buildkit_key="release-buildkit-superplane-${arch}-$(input_checksum Dockerfile go.mod go.sum scripts/docker \
        release/cursor-login web_src/package{,-lock}.json)"
      ;;
    *) echo "Unknown release image: $component" >&2; exit 2 ;;
  esac
}

restore_release_caches() {
  mkdir -p tmp/go tmp/go-build "$cache_dir"
  cache restore "go-mod-$(checksum go.sum),go-mod"
  cache restore "go-build-$(awk '/^go / {print $2}' go.mod)-$(checksum go.sum),go-build-$(awk '/^go / {print $2}' go.mod)"
  cache restore "$npm_key"
  rm -f "$cache_dir/generated-restored"
  if CACHE_FAIL_ON_ERROR=true cache restore "$generated_key" && [[ -s "$cache_dir/generated.tar" ]] &&
    tar -xf "$cache_dir/generated.tar" "${generated_paths[@]}"; then
    touch "$cache_dir/generated-restored"
  elif ! docker image inspect "$generator_image" >/dev/null 2>&1; then
    cache restore "$generator_key"
    if [[ -s "$cache_dir/generator.tar" ]] && ! docker load -i "$cache_dir/generator.tar"; then
      echo "Could not load the cached OpenAPI generator. Code generation will pull it."
    fi
  fi

  if [[ -n "$component" ]]; then
    # Do not import an incomplete OCI layout after a restore error.
    if ! CACHE_FAIL_ON_ERROR=true cache restore "$buildkit_key"; then
      rm -rf "$cache_dir/buildkit-$component"
    fi
  fi
  rm -f "$cache_dir/generated.tar" "$cache_dir/generator.tar"
}

store_release_caches() {
  if [[ -d "$cache_dir/npm/_cacache" ]]; then
    cache store "$npm_key" "$cache_dir/npm/_cacache"
  fi
  if [[ ! -f "$cache_dir/generated-restored" ]] && ! cache has_key "$generated_key"; then
    if tar -cf "$cache_dir/generated.tar" "${generated_paths[@]}"; then
      cache store "$generated_key" "$cache_dir/generated.tar"
    fi
    rm -f "$cache_dir/generated.tar"
  fi
  if ! cache has_key "$generator_key" && docker image inspect "$generator_image" >/dev/null 2>&1; then
    if docker save -o "$cache_dir/generator.tar" "$generator_image"; then
      cache store "$generator_key" "$cache_dir/generator.tar"
    fi
    rm -f "$cache_dir/generator.tar"
  fi
  if [[ -n "$component" && -s "$cache_dir/buildkit-$component/index.json" ]]; then
    # BuildKit exports are large. Prefer to keep caches that jobs still use.
    cache store "$buildkit_key" "$cache_dir/buildkit-$component" --cleanup-by ACCESS_TIME
  fi
}

case "$action" in
  restore) set_cache_keys; restore_release_caches ;;
  store)
    if [[ "${SEMAPHORE_GIT_BRANCH:-}" == main ]]; then
      set_cache_keys
      store_release_caches
    fi
    ;;
  *) echo "Unknown release cache action: $action" >&2; exit 2 ;;
esac
