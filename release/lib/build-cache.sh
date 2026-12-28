#!/usr/bin/env bash

release_cache_dir=tmp/release-cache

release_build_cache_flags() {
  local directory="${PWD}/${release_cache_dir}/buildkit/$1"
  build_cache_flags=()
  [[ ${RELEASE_PREPARE_CACHE:-} == 1 && -d "$directory" ]] || return 0

  if [[ -f "$directory/hit" ]]; then
    build_cache_flags+=(--cache-from "type=local,src=${directory}/restore")
  elif [[ ${SEMAPHORE_GIT_BRANCH:-} == main ]]; then
    # The final image contains the Runner browser and media layers. Do not
    # export unrelated intermediate layers or a second copy of the Go cache.
    build_cache_flags+=(--cache-to "type=local,dest=${directory}/export,mode=min,oci-mediatypes=true,image-manifest=true,ignore-error=true")
  fi
}
