#!/usr/bin/env bash

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cache_script="$repo_root/scripts/ci_release_cache.sh"
test_dir="$(mktemp -d)"
trap 'rm -rf "$test_dir"' EXIT
export TEST_CACHE="$test_dir/cache"
mkdir "$TEST_CACHE" "$test_dir/checkout"
cd "$test_dir/checkout"

# Use real tar archives to model Semaphore's immutable cache entries.
cache() {
  local key="${2%%,*}"
  case "$1" in
    restore)
      if [[ ! -f "$TEST_CACHE/$key" ]]; then
        key="${2#*,}"
      fi
      if [[ -f "$TEST_CACHE/$key" ]]; then tar -xf "$TEST_CACHE/$key"; fi
      ;;
    has_key) test -f "$TEST_CACHE/$key" ;;
    store) if [[ ! -f "$TEST_CACHE/$key" ]]; then tar -cf "$TEST_CACHE/$key" "$3"; fi ;;
  esac
}
checksum() { sha256sum "$1" | cut -d ' ' -f 1; }
docker() {
  case "$1" in
    image) test -f "$TEST_CACHE/image-present" ;;
    save) printf '%s\n' "$4" >"$3" ;;
    load) cp "$3" "$TEST_CACHE/image-present" ;;
    *) return 1 ;;
  esac
}
export -f cache checksum docker

git init -q
mkdir -p protos web_src
cp "$repo_root/Makefile" .
printf 'go 1.27.5\n' >go.mod
printf 'fixtures\n' >go.sum
printf '{}\n' >web_src/package-lock.json
printf 'syntax = "proto3";\n' >protos/test.proto
git add .
git -c user.name=Fixture -c user.email=fixture@example.com commit -qm fixture

# A cold job falls through to generation. Model the outputs of successful setup.
bash "$cache_script" restore runner
test ! -e tmp/release-cache/generated-restored
mkdir -p pkg/protos pkg/openapi_client web_src/src/api-client api/swagger tmp/release-cache/npm/_cacache
mkdir -p tmp/release-cache/buildkit-runner
printf '{}\n' >tmp/release-cache/buildkit-runner/index.json
for path in pkg/protos/test.pb.go pkg/openapi_client/client.go web_src/src/api-client/index.ts \
  api/swagger/superplane.swagger.json tmp/release-cache/npm/_cacache/fixture; do
  printf 'fixture\n' >"$path"
done
printf 'tracked\n' >api/swagger/swagger-ui.html
touch "$TEST_CACHE/image-present"
SEMAPHORE_GIT_BRANCH=release/v1.0.x bash "$cache_script" store runner
test "$(ls -A "$TEST_CACHE")" = image-present
SEMAPHORE_GIT_BRANCH=main bash "$cache_script" store runner
touch tmp/go/module tmp/go-build/compiled
cache store "go-mod-$(checksum go.sum)" tmp/go
cache store go-build-1.27.5 tmp/go-build

rm -rf pkg web_src/src tmp
rm api/swagger/superplane.swagger.json "$TEST_CACHE/image-present"
bash "$cache_script" restore runner
test -f tmp/go/module
test -f tmp/go-build/compiled
test -f tmp/release-cache/generated-restored
test -f tmp/release-cache/npm/_cacache/fixture
test -f pkg/protos/test.pb.go
test -f pkg/openapi_client/client.go
test -f web_src/src/api-client/index.ts
test -f api/swagger/superplane.swagger.json
test -s tmp/release-cache/buildkit-runner/index.json
test ! -f "$TEST_CACHE/image-present"

# Changed proto inputs must regenerate, but can reuse the pinned generator image.
printf 'message Changed {}\n' >>protos/test.proto
git add protos
git -c user.name=Fixture -c user.email=fixture@example.com commit -qm changed-proto
bash "$cache_script" restore
test ! -e tmp/release-cache/generated-restored
test "$(<"$TEST_CACHE/image-present")" = "$(make -s openapi.generator.image)"
test "$(<api/swagger/swagger-ui.html)" = tracked

echo "Release prepare cache tests passed."
