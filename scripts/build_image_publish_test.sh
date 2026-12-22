#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
mkdir -p "$fixture"/{bin,scripts,ee,db/migrations,db/data_migrations,api/swagger,rbac,templates}
cp "$root/Makefile" "$root/LICENSE" "$root/NOTICE" "$root/docker-entrypoint.sh" "$fixture/"
cp "$root/ee/LICENSE" "$fixture/ee/"
cp "$root/scripts/build-image" "$root/scripts/push-image" "$fixture/scripts/"

REAL_MAKE=$(command -v make)
REAL_SLEEP=$(command -v sleep)
export REAL_MAKE REAL_SLEEP
export EVENTS="$fixture/events"
export IMAGE=fixture-image REGISTRY_HOST=registry.invalid/fixture GHCR_PUSH_TOKEN=test-token
export SEMAPHORE_GIT_REF_TYPE=branch SEMAPHORE_GIT_BRANCH=main CI=1
hosted="$REGISTRY_HOST/$IMAGE:test-tag"
selfhosted="$hosted-selfhosted"
log="$fixture/job.log"

# Bypass compilation and packaging but run the real scan, login and push recipes.
cat > "$fixture/bin/make" <<'MAKE'
#!/usr/bin/env bash
case "$1" in
  image.prepare|image.package) exit 0 ;;
  *) exec "$REAL_MAKE" "$@" ;;
esac
MAKE

cat > "$fixture/bin/git" <<'GIT'
#!/usr/bin/env bash
test "$*" = 'rev-list -1 HEAD -- .' && echo test-tag
GIT

cat > "$fixture/bin/docker" <<'DOCKER'
#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  compose)
    case "$*" in
      *' up '*|*'npm install'*|*'npx vite build'*) exit 0 ;;
      *'--image-archive /app/'*)
        archive=${!#}
        scan_tag=$(cat "${archive#/app/}")
        if [[ "$SCENARIO" == scan_failure && "$scan_tag" == *-selfhosted ]]; then
          echo "scan failed $scan_tag" >> "$EVENTS"
          exit 1
        fi
        echo "scan passed $scan_tag" >> "$EVENTS"
        exit 0 ;;
    esac ;;
  save)
    printf '%s\n' "$4" > "$3"
    exit 0 ;;
  login)
    test "$(cat)" = test-token
    echo login >> "$EVENTS"
    exit 0 ;;
  tag)
    echo "tag $3" >> "$EVENTS"
    if [[ "$SCENARIO" == tag_failure ]]; then
      echo 'tagging failed' >&2
      exit 1
    fi
    exit 0 ;;
  push)
    echo "push $2" >> "$EVENTS"
    if [[ "$2" != *-selfhosted ]]; then
      case "$SCENARIO" in
        recovery)
          if [[ $(grep -Fxc "push $2" "$EVENTS") == 1 ]]; then
            echo 'unknown blob' >&2
            exit 7
          fi ;;
        persistent) echo 'unknown blob'; exit 7 ;;
        auth_failure) echo 'unauthorized: authentication required' >&2; exit 8 ;;
      esac
    fi
    echo "published $2" >> "$EVENTS"
    exit 0 ;;
esac
echo "Unexpected Docker command: $*" >&2
exit 1
DOCKER

cat > "$fixture/bin/sleep" <<'SLEEP'
#!/usr/bin/env bash
echo "delay $1" >> "$EVENTS"
SLEEP

cat > "$fixture/scripts/upload-static-assets-r2" <<'UPLOAD'
set -euo pipefail
# Give the build time to reach the upload wait before the upload completes.
"$REAL_SLEEP" 0.2
if [[ "$SCENARIO" == upload_failure ]]; then
  echo 'upload failed' >> "$EVENTS"
  exit 1
fi
echo 'upload passed' >> "$EVENTS"
UPLOAD

chmod +x "$fixture/bin/"*
export PATH="$fixture/bin:$PATH"
unset MAKEFLAGS MAKEOVERRIDES MAKELEVEL
cd "$fixture"

run_job() {
  export SCENARIO="$1"
  local expected="$2" status=0
  shift 2
  : > "$EVENTS"
  "$@" > "$log" 2>&1 || status=$?
  if [[ ( "$expected" == success && "$status" != 0 ) || ( "$expected" == failure && "$status" == 0 ) ]]; then
    echo "$SCENARIO: expected $expected, got exit status $status" >&2
    cat "$log" "$EVENTS" >&2
    exit 1
  fi
}

assert_publish_events() {
  diff -u - <(grep -E '^(login|tag |push |delay |published )' "$EVENTS" || true)
}

make image.ci.up
make dev.setup.npm
run_job recovery success bash scripts/build-image
grep -Fq 'unknown blob' "$log"
grep -F "$hosted" "$log" | grep -F 'attempt 2/3' >/dev/null
gates=$(sed '/^push /,$d' "$EVENTS")
grep -Fxq "scan passed $IMAGE:test-tag" <<< "$gates"
grep -Fxq "scan passed $IMAGE:test-tag-selfhosted" <<< "$gates"
grep -Fxq 'upload passed' <<< "$gates"
assert_publish_events <<EOF
login
tag $hosted
push $hosted
delay 2
push $hosted
published $hosted
tag $selfhosted
push $selfhosted
published $selfhosted
EOF

run_job persistent failure bash scripts/build-image
test "$(grep -Fxc 'unknown blob' "$log")" -eq 3
grep -F "$hosted" "$log" | grep -F 'attempt 3/3' | grep -F 'failed' >/dev/null
assert_publish_events <<EOF
login
tag $hosted
push $hosted
delay 2
push $hosted
delay 4
push $hosted
EOF

run_job auth_failure failure bash scripts/build-image
grep -Fq 'unauthorized: authentication required' "$log"
assert_publish_events <<EOF
login
tag $hosted
push $hosted
EOF

run_job upload_failure failure bash scripts/build-image
grep -Fxq 'upload failed' "$EVENTS"
assert_publish_events </dev/null

run_job scan_failure failure bash scripts/build-image
grep -Fxq "scan failed $IMAGE:test-tag-selfhosted" "$EVENTS"
assert_publish_events </dev/null

run_job tag_failure failure make image.push IMAGE_TAG=test-tag
grep -Fq 'tagging failed' "$log"
assert_publish_events <<< "tag $hosted"

SEMAPHORE_GIT_BRANCH=feature run_job non_main success bash scripts/build-image
diff -u - "$EVENTS" <<< "scan passed $IMAGE:test-tag"

echo 'Image publication tests passed.'
