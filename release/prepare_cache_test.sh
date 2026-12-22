#!/usr/bin/env bash

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
export CACHE_FIXTURE="$scratch/cache" TEST_LOG="$scratch/log" LOCAL_IMAGE="$scratch/local-image"
export REAL_MAKE
REAL_MAKE="$(command -v make)"
export PATH="$scratch/bin:$PATH"
mkdir -p "$scratch/bin" "$CACHE_FIXTURE" "$scratch/checkout"
cd "$scratch/checkout"
cp "$repo_root/Makefile" .
mkdir -p scripts release/lib protos api/swagger web_src
cp "$repo_root"/scripts/{ci_release_cache.sh,docker-pull-retry} scripts/
cp "$repo_root"/release/lib/{build-cache.sh,image-build-prerequisites.sh} release/lib/
printf 'syntax = "proto3";\n' >protos/test.proto
printf 'go 1.27.5\n' >go.mod
touch go.sum
printf '{}\n' >web_src/package-lock.json
printf 'Tracked Swagger UI\n' >api/swagger/swagger-ui.html
git init -q
git add .
git -c user.name=Fixture -c user.email=fixture@example.com commit -qm 'Add release inputs'

cat >"$scratch/bin/cache" <<'CACHE'
#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  usage) echo "FREE SPACE: ${CACHE_FREE_SPACE:-9.6G}" ;;
  has_key) test -f "$CACHE_FIXTURE/$2" ;;
  store)
    echo "store $2" >>"$TEST_LOG"
    tar -cf "$CACHE_FIXTURE/$2" "$3"
    ;;
  restore)
    echo "restore $2" >>"$TEST_LOG"
    [[ ${CACHE_UNAVAILABLE:-0} == 0 ]] || exit 1
    key="${2#^}"
    key="${key%\$}"
    if [[ -f "$CACHE_FIXTURE/$key" ]]; then
      tar -xf "$CACHE_FIXTURE/$key"
      if [[ ${TRUNCATE_CODEGEN:-0} == 1 && $key == release-codegen-* ]]; then
        rm tmp/release-cache/codegen/pkg/protos/me/extra.pb.go
      fi
    fi
    ;;
esac
CACHE
cat >"$scratch/bin/checksum" <<'CHECKSUM'
#!/usr/bin/env bash
md5sum "$1" | cut -d' ' -f1
CHECKSUM
cat >"$scratch/bin/docker" <<'DOCKER'
#!/usr/bin/env bash
set -euo pipefail
case "$*" in
  'version --format '*) echo linux/amd64 ;;
  'image inspect '*) [[ -f $LOCAL_IMAGE ]] && cat "$LOCAL_IMAGE" ;;
  'image save '*) cat "$LOCAL_IMAGE" ;;
  'image load '*)
    echo 'docker load' >>"$TEST_LOG"
    if [[ ${WRONG_IMAGE_PLATFORM:-0} == 1 ]]; then
      echo linux/arm64 >"$LOCAL_IMAGE"
    else
      gzip -dc "$4" >"$LOCAL_IMAGE"
    fi
    ;;
  'pull --platform linux/amd64 openapitools/openapi-generator-cli:'*)
    echo "docker $*" >>"$TEST_LOG"; echo linux/amd64 >"$LOCAL_IMAGE" ;;
  *' ps --status running -q app') echo app-id ;;
  *' npm install '*)
    [[ $* == *'--prefer-offline --cache /app/tmp/release-cache/npm'* ]]
    echo 'npm install' >>"$TEST_LOG"
    mkdir -p tmp/release-cache/npm/{_cacache,_logs}
    touch tmp/release-cache/npm/{_cacache/package,_logs/log}
    ;;
  *) echo "Unexpected Docker command: $*" >&2; exit 1 ;;
esac
DOCKER
cat >"$scratch/bin/make" <<'MAKE'
#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  pb.gen)
    echo 'pb.gen' >>"$TEST_LOG"
    scripts/docker-pull-retry "$("$REAL_MAKE" -s release.cache.openapi-image)" "${2#*=}"
    mkdir -p pkg/{protos/me,openapi_client} web_src/src/api-client
    printf 'generated\n' | tee pkg/protos/me/{me.pb.go,me.pb.gw.go,extra.pb.go} \
      pkg/openapi_client/client.go web_src/src/api-client/{index.ts,sdk.gen.ts,types.gen.ts} \
      api/swagger/superplane.swagger.json >/dev/null
    ;;
  dev.setup.go|dev.setup.runner.fleet|db.create|db.migrate) echo "$1" >>"$TEST_LOG" ;;
  *) exec "$REAL_MAKE" "$@" ;;
esac
MAKE
chmod +x "$scratch/bin/"*

export CI=true RELEASE_PREPARE_CACHE=1 SEMAPHORE_GIT_BRANCH=main
source release/lib/build-cache.sh
restore() { bash scripts/ci_release_cache.sh restore; }
store() { bash scripts/ci_release_cache.sh store all; }
setup() { make -s dev.setup; }

# Both Go caches must fit within the available quota before an upload.
restore
printf 'Go module\n' >tmp/go/module
printf 'Compiled Go package\n' >tmp/go-build/compiled
CACHE_FREE_SPACE=64M store
if grep -q '^store go-' "$TEST_LOG"; then
  echo 'A release job uploaded a Go cache without enough free space.' >&2
  exit 1
fi

# Cold setup pulls the pin, installs packages, and runs the rest of setup.
setup
grep -q '^docker pull --platform linux/amd64 openapitools/openapi-generator-cli:' "$TEST_LOG"
grep -qx 'dev.setup.go' "$TEST_LOG"
grep -qx 'db.migrate' "$TEST_LOG"
store
grep -q '^store go-mod-' "$TEST_LOG"
grep -q '^store go-build-' "$TEST_LOG"
tar -tf "$CACHE_FIXTURE"/release-npm-* | grep -q '/_cacache/package$'
if tar -tf "$CACHE_FIXTURE"/release-npm-* | grep -q '_logs'; then exit 1; fi

# A fresh checkout on another branch restores all outputs without loading the image.
rm -rf tmp pkg web_src/src "$LOCAL_IMAGE"
rm api/swagger/superplane.swagger.json
export SEMAPHORE_GIT_BRANCH=release/v1.0.0
: >"$TEST_LOG"
restore
setup
store
grep -qx 'npm install' "$TEST_LOG"
grep -qx 'dev.setup.go' "$TEST_LOG"
if grep -Eq '^(pb.gen|docker |store |restore .*release-openapi-image)' "$TEST_LOG"; then
  echo 'A warm non-main job regenerated API files, transferred the image, or wrote a cache.' >&2
  exit 1
fi
test -s pkg/protos/me/extra.pb.go
test -s pkg/openapi_client/client.go
test -s web_src/src/api-client/sdk.gen.ts
test -s api/swagger/superplane.swagger.json
git diff --exit-code -- api/swagger/swagger-ui.html

# An incomplete archive and a changed proto each require generation. An image
# from the archive avoids the pull in both cases. Neither branch can store.
for miss in incomplete changed-proto; do
  rm -f "$LOCAL_IMAGE"
  : >"$TEST_LOG"
  if [[ $miss == incomplete ]]; then
    TRUNCATE_CODEGEN=1 restore
  else
    printf '// changed input\n' >>protos/test.proto
    git add protos/test.proto
    restore
  fi
  setup
  store
  grep -qx 'pb.gen' "$TEST_LOG"
  grep -qx 'docker load' "$TEST_LOG"
  grep -qx 'npm install' "$TEST_LOG"
  if grep -Eq '^(docker pull|store )' "$TEST_LOG"; then exit 1; fi
done

rm -f "$LOCAL_IMAGE"
: >"$TEST_LOG"
WRONG_IMAGE_PLATFORM=1 restore
setup
grep -qx 'docker load' "$TEST_LOG"
grep -q '^docker pull --platform linux/amd64 openapitools/openapi-generator-cli:' "$TEST_LOG"

rm -f "$LOCAL_IMAGE"
: >"$TEST_LOG"
CACHE_UNAVAILABLE=1 restore
setup
grep -qx 'pb.gen' "$TEST_LOG"
grep -qx 'npm install' "$TEST_LOG"
grep -qx 'dev.setup.go' "$TEST_LOG"
grep -q '^docker pull --platform linux/amd64 openapitools/openapi-generator-cli:' "$TEST_LOG"

assert_runner_cache_flags() {
  release_build_cache_flags runner-local
  if [[ ${#build_cache_flags[@]} != "$#" || ${build_cache_flags[*]} != "$*" ]]; then
    echo "Expected Runner cache flags [$*], got [${build_cache_flags[*]}] on $SEMAPHORE_GIT_BRANCH" >&2
    exit 1
  fi
}

write_blob() {
  local content="$1" digest
  digest="$(printf '%s' "$content" | sha256sum | cut -d' ' -f1)"
  printf '%s' "$content" >"$export_dir/blobs/sha256/$digest"
  printf 'sha256:%s\n' "$digest"
}

# A cold main job exports a Runner cache, and later jobs import it on either branch.
export SEMAPHORE_GIT_BRANCH=main
runner_cache="$PWD/tmp/release-cache/buildkit/runner-local"
export_dir="$runner_cache/export"
restore_dir="$runner_cache/restore"
export_spec="type=local,dest=$export_dir,mode=min,oci-mediatypes=true,image-manifest=true,ignore-error=true"
bash scripts/ci_release_cache.sh restore runner-local
assert_runner_cache_flags --cache-to "$export_spec"
mkdir -p "$export_dir/blobs/sha256"
config="$(write_blob '{"layers":[],"records":[]}')"
layer="$(write_blob 'Runner layer')"
manifest="$(write_blob "$(jq -cn --arg config "$config" --arg layer "$layer" '{
  schemaVersion: 2,
  config: {mediaType: "application/vnd.buildkit.cacheconfig.v0", digest: $config},
  layers: [{digest: $layer}]
}')")"
printf '{"schemaVersion":2,"manifests":[{"digest":"%s"}]}\n' "$manifest" >"$export_dir/index.json"
bash scripts/ci_release_cache.sh store images runner-local
for branch in main release/v1.0.0; do
  export SEMAPHORE_GIT_BRANCH="$branch"
  bash scripts/ci_release_cache.sh restore runner-local
  assert_runner_cache_flags --cache-from "type=local,src=$restore_dir"
done

# A damaged layer must invalidate the hit. Only main exports a replacement.
runner_archive=("$CACHE_FIXTURE"/release-buildkit-v1-runner-local-*)
printf 'damaged layer\n' >"$restore_dir/blobs/sha256/${layer#sha256:}"
tar -cf "${runner_archive[0]}" "${restore_dir#"$PWD/"}"
bash scripts/ci_release_cache.sh restore runner-local
assert_runner_cache_flags
test ! -e "$restore_dir"
export SEMAPHORE_GIT_BRANCH=main
bash scripts/ci_release_cache.sh restore runner-local
assert_runner_cache_flags --cache-to "$export_spec"
test ! -e "$restore_dir"

echo 'Release prepare cache tests passed.'
