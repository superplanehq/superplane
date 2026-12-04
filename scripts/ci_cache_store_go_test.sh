#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

# Exercise the upload policy without contacting the Semaphore cache service.
checksum() {
  echo fixture-checksum
}

cache() {
  echo "cache $*"
}

export -f checksum cache

# Semaphore reports the target branch as SEMAPHORE_GIT_BRANCH for PR builds.
for ref_type in pull-request tag ""; do
  output="$(SEMAPHORE_GIT_REF_TYPE="$ref_type" SEMAPHORE_GIT_BRANCH=main bash scripts/ci_cache_store_go.sh)"
  if [[ "$output" == *"cache store"* ]]; then
    echo "Unexpected cache upload for ref type: $ref_type" >&2
    exit 1
  fi
done

for branch in feature ""; do
  output="$(SEMAPHORE_GIT_REF_TYPE=branch SEMAPHORE_GIT_BRANCH="$branch" bash scripts/ci_cache_store_go.sh)"
  if [[ "$output" == *"cache store"* ]]; then
    echo "Unexpected cache upload for branch: $branch" >&2
    exit 1
  fi
done

go_version="$(awk '/^go / {print $2}' go.mod)"
output="$(SEMAPHORE_GIT_REF_TYPE=branch SEMAPHORE_GIT_BRANCH=main bash scripts/ci_cache_store_go.sh)"
expected="cache store go-mod-fixture-checksum tmp/go
cache store go-build-${go_version}-fixture-checksum tmp/go-build"
if [[ "$output" != "$expected" ]]; then
  echo "Default branch did not upload both Go caches with the expected keys." >&2
  exit 1
fi

echo "Go cache upload policy tests passed."
