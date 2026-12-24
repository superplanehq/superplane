#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
export PATH="$fixture:$PATH" PUSH_LOG="$fixture/pushes"

cat >"$fixture/docker" <<'DOCKER'
#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  tag) exit 0 ;;
  push)
    echo "$2" >>"$PUSH_LOG"
    if [[ $(wc -l <"$PUSH_LOG") -le $FAILURES ]]; then
      echo "$PUSH_ERROR" >&2
      exit 1
    fi ;;
  *) exit 2 ;;
esac
DOCKER
printf '#!/bin/sh\nexit 0\n' >"$fixture/sleep"
chmod +x "$fixture/docker" "$fixture/sleep"

check_push() {
  local failures="$1" error="$2" expected_status="$3" attempts="$4" status=0
  : >"$PUSH_LOG"
  FAILURES="$failures" PUSH_ERROR="$error" make image.push REGISTRY_HOST=registry.invalid \
    IMAGE=app IMAGE_TAG=test >"$fixture/output" 2>&1 || status=$?
  if [[ $status -ne $expected_status || $(wc -l <"$PUSH_LOG") -ne $attempts ||
        $(sort -u "$PUSH_LOG") != registry.invalid/app:test ]]; then
    cat "$fixture/output" "$PUSH_LOG" >&2
    exit 1
  fi
}

check_push 0 '' 0 1
check_push 1 'unknown blob' 0 2
check_push 3 'unknown blob' 2 3
check_push 1 'denied' 2 1
echo 'Image push tests passed.'
