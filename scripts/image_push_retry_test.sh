#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
export PATH="$fixture:$PATH" CALLS="$fixture/calls"

cat > "$fixture/docker" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'docker %s\n' "$*" >> "$CALLS"
case "$1:$SCENARIO" in
  tag:missing)
    echo 'No such image' >&2
    exit 1
    ;;
  tag:*) exit 0 ;;
  push:denied)
    echo 'denied: requested access to the resource is denied' >&2
    exit 1
    ;;
  push:recover)
    if [[ -f "$CALLS.pushed" ]]; then
      echo 'digest: sha256:test-manifest'
      exit 0
    fi
    touch "$CALLS.pushed"
    ;;
  push:persistent) ;;
  *) exit 99 ;;
esac
echo 'unknown blob' >&2
exit 1
EOF

cat > "$fixture/sleep" <<'EOF'
#!/usr/bin/env bash
printf 'sleep %s\n' "$*" >> "$CALLS"
EOF
chmod +x "$fixture/docker" "$fixture/sleep"

run_case() {
  local scenario="$1" tag="$2" status=0
  local registry='registry.example.test/disposable'
  local ref="$registry/superplane:$tag"
  local push="docker push $ref"
  local expected="docker tag superplane:$tag $ref" output

  : > "$CALLS"
  rm -f "$CALLS.pushed"
  output=$(SCENARIO="$scenario" make --no-print-directory -s image.push \
    IMAGE=superplane IMAGE_TAG="$tag" REGISTRY_HOST="$registry" 2>&1) || status=$?

  case "$scenario" in
    recover)
      expected+=$'\n'"$push"$'\nsleep 5\n'"$push"
      [[ "$status" == 0 && "$output" == *'digest: sha256:test-manifest'* &&
        "$output" == *"$ref"*'attempt 1/3'*'retrying in 5s'* ]]
      ;;
    persistent)
      expected+=$'\n'"$push"$'\nsleep 5\n'"$push"$'\nsleep 10\n'"$push"
      [[ "$status" != 0 && "$output" == *'unknown blob'* &&
        "$output" == *"$ref"*'attempt 2/3'*'retrying in 10s'* ]]
      ;;
    denied)
      expected+=$'\n'"$push"
      [[ "$status" != 0 && "$output" == *'requested access to the resource is denied'* ]]
      ;;
    missing)
      [[ "$status" != 0 && "$output" == *'No such image'* ]]
      ;;
  esac || {
    printf '%s\n' "$output" >&2
    return 1
  }
  diff -u <(printf '%s\n' "$expected") "$CALLS"
}

for test_case in 'recover retry-test' 'recover retry-test-selfhosted' \
    'persistent retry-test' 'denied retry-test' 'missing retry-test'; do
  read -r scenario tag <<< "$test_case"
  run_case "$scenario" "$tag" || {
    echo "Image push test failed: $scenario ($tag)" >&2
    exit 1
  }
done

echo 'Image push retry tests passed.'
