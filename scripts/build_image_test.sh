#!/usr/bin/env bash
# Exercise the main publication path with real Make and isolated dependencies.
set -euo pipefail

repo_root="$(cd "$(dirname "$0")/.." && pwd)"
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
repo="$fixture/repo"
mkdir -p "$fixture/bin" "$repo/"{scripts,db/migrations,db/data_migrations,api/swagger,rbac,templates,ee}
cp "$repo_root/Makefile" "$repo/"
cp "$repo_root/scripts/build-image" "$repo/scripts/"
touch "$repo/"{LICENSE,NOTICE,docker-entrypoint.sh,ee/LICENSE}

export REAL_MAKE="$(command -v make)"
export TRACE="$fixture/trace"
export SEMAPHORE_GIT_REF_TYPE=branch SEMAPHORE_GIT_BRANCH=main
unset MAKEFLAGS MFLAGS MAKEOVERRIDES

cat > "$fixture/bin/make" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  image.prepare|image.auth)
    echo "$1" >> "$TRACE"
    ;;
  image.package|image.scan)
    echo "$1 $2" >> "$TRACE"
    ;;
  image.push)
    exec "$REAL_MAKE" "$@" IMAGE=superplane REGISTRY_HOST=registry.test:5000
    ;;
  *) echo "Unexpected make target: $1" >&2; exit 1 ;;
esac
MOCK

cat > "$fixture/bin/docker" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  compose)
    for arg in "$@"; do
      case "$arg" in
        VITE_ASSET_BASE_URL=) echo 'build selfhosted' >> "$TRACE" ;;
        VITE_ASSET_BASE_URL=*) echo 'build hosted' >> "$TRACE" ;;
      esac
    done
    ;;
  tag) echo "tag $3" >> "$TRACE" ;;
  push)
    echo "push $2" >> "$TRACE"
    if [[ "$2" == *-selfhosted && ( "$SCENARIO" == persistent || ! -f "$TRACE.failed-once" ) ]]; then
      touch "$TRACE.failed-once"
      echo 'unknown blob' >&2
      exit 1
    fi
    ;;
  *) echo "Unexpected Docker command: $1" >&2; exit 1 ;;
esac
MOCK

cat > "$fixture/bin/git" <<'MOCK'
#!/usr/bin/env bash
echo test-sha
MOCK

cat > "$fixture/bin/sleep" <<'MOCK'
#!/usr/bin/env bash
echo "retry delay $1" >> "$TRACE"
MOCK

cat > "$repo/scripts/upload-static-assets-r2" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
# Hold the upload open until both scans finish to exercise the wait before push.
for ((attempt=0; attempt<100; attempt++)); do
  if grep -qx 'image.scan IMAGE_TAG=test-sha-selfhosted' "$TRACE"; then
    echo "upload $SCENARIO" >> "$TRACE"
    [[ "$SCENARIO" != upload-failure ]]
    exit
  fi
  /bin/sleep 0.05
done
echo 'Timed out waiting for both scans' >&2
exit 1
MOCK

chmod +x "$fixture/bin/"*
export PATH="$fixture/bin:$PATH"

run_build() {
  export SCENARIO="$1"
  : > "$TRACE"
  rm -f "$TRACE.failed-once"
  bash "$repo/scripts/build-image" > "$fixture/output" 2>&1
}

build_and_scan='image.prepare
build hosted
image.package IMAGE_TAG=test-sha
image.scan IMAGE_TAG=test-sha
build selfhosted
image.package IMAGE_TAG=test-sha-selfhosted
image.scan IMAGE_TAG=test-sha-selfhosted'
hosted='registry.test:5000/superplane:test-sha'
selfhosted="$hosted-selfhosted"
publish="image.auth
tag $hosted
push $hosted
tag $selfhosted
push $selfhosted
retry delay 5
push $selfhosted"

run_build transient || { cat "$fixture/output" >&2; exit 1; }
diff -u - "$TRACE" <<EOF
$build_and_scan
upload transient
$publish
EOF
test "$(grep -xc 'unknown blob' "$fixture/output")" -eq 1

if run_build persistent; then
  echo 'Persistent push failure must fail the image job' >&2
  exit 1
fi
diff -u - "$TRACE" <<EOF
$build_and_scan
upload persistent
$publish
retry delay 10
push $selfhosted
EOF
test "$(grep -xc 'unknown blob' "$fixture/output")" -eq 3

if run_build upload-failure; then
  echo 'Failed upload must fail the image job' >&2
  exit 1
fi
diff -u - "$TRACE" <<EOF
$build_and_scan
upload upload-failure
EOF

echo 'CI image publication tests passed.'
