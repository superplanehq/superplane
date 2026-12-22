#!/usr/bin/env bash
set -euo pipefail

fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
export PUSH_LOG="$fixture/push.log"

cat > "$fixture/docker" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
echo "$*" >> "$PUSH_LOG"
if [[ $1 == tag ]]; then
  exit 0
fi
if [[ $MODE == persistent || ($MODE == transient && $(grep -cFx "push $2" "$PUSH_LOG") == 1) ]]; then
  echo 'unknown blob' >&2
  exit 1
fi
if [[ $MODE == denied ]]; then
  echo 'denied: access forbidden' >&2
  exit 1
fi
SH
chmod +x "$fixture/docker"
export PATH="$fixture:$PATH"

check_push() {
  local tag="$1" mode="$2" expected_pushes="$3" expected_status="$4" diagnostic="$5"
  local registry=localhost:5000 image=superplane-test status=0
  local ref="$registry/$image:$tag"
  : > "$PUSH_LOG"
  MODE="$mode" make image.push IMAGE="$image" IMAGE_TAG="$tag" REGISTRY_HOST="$registry" \
    > "$fixture/output" 2>&1 || status=$?

  if [[ $expected_status == ok && $status != 0 || $expected_status == error && $status == 0 ]]; then
    cat "$fixture/output" >&2
    return 1
  fi
  grep -F "$diagnostic" "$fixture/output"
  diff -u <(
    echo "tag $image:$tag $ref"
    for ((attempt=1; attempt<=expected_pushes; attempt++)); do
      echo "push $ref"
    done
  ) "$PUSH_LOG"
}

check_push hosted transient 2 ok 'unknown blob'
check_push hosted-selfhosted transient 2 ok 'unknown blob'
check_push hosted-selfhosted persistent 3 error 'unknown blob'
check_push hosted denied 1 error 'denied: access forbidden'
echo 'Image push tests passed.'
