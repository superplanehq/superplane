#!/usr/bin/env bash

release_buildkit_cache_args() {
  local cache_dir="tmp/release-cache/buildkit-$1"
  buildkit_cache_from=()
  buildkit_cache_to=()
  if [[ "${RELEASE_PREPARE_CACHE:-}" != 1 ]]; then
    return
  fi
  if [[ -s "$cache_dir/index.json" ]]; then
    buildkit_cache_from=(--cache-from "type=local,src=$cache_dir")
  elif [[ "${SEMAPHORE_GIT_BRANCH:-}" == main ]]; then
    buildkit_cache_to=(--cache-to "type=local,dest=$cache_dir,mode=max,ignore-error=true")
  fi
}
