#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "$0")/.." && pwd)"
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT

cat >"$fixture/go" <<'GO'
#!/usr/bin/env bash
set -euo pipefail
[[ "$*" == "install -tags postgres,file $TOOL" ]] || exit 90
echo attempt >> "$STATE/attempts"
if [ "$(wc -l < "$STATE/attempts")" -le "$FAILURES" ]; then
  printf '%s\n' "$DIAGNOSTIC" >&2
  exit 17
fi
GO
chmod +x "$fixture/go"
export PATH="$fixture:$PATH" STATE="$fixture" TOOL=example.org/cmd/tool@v1.0.0

run_case() {
  local name="$1" failures="$2" diagnostic="$3" expected_attempts="$4" expected_status="$5"
  local status=0 attempts=0
  rm -f "$STATE/attempts"
  FAILURES="$failures" DIAGNOSTIC="$diagnostic" \
    sh "$repo_root/scripts/docker/go-install-retry.sh" -tags postgres,file "$TOOL" \
    >"$STATE/output" 2>&1 || status=$?
  if [ -f "$STATE/attempts" ]; then
    attempts=$(wc -l < "$STATE/attempts")
  fi
  if [ "$status" -ne "$expected_status" ] || [ "$attempts" -ne "$expected_attempts" ] ||
    ! grep -Fxq -- "$diagnostic" "$STATE/output"; then
    cat "$STATE/output" >&2
    echo "FAIL $name: got $attempts attempts and status $status" >&2
    exit 1
  fi
  echo "PASS $name"
}

stream_error='stream error: stream ID 45; INTERNAL_ERROR; received from peer'
lookup_error="go: verifying module: reading https://sum.golang.org/lookup/example.org/tool@v1.0.0: $stream_error"
tile_error="verifying module: reading https://sum.golang.org/tile/8/1/955: $stream_error"
mismatch=$'verifying module: checksum mismatch\n\nSECURITY ERROR'

run_case 'checksum lookup recovers' 1 $'go: downloading example.org/tool v1.0.0\n'"$lookup_error" 2 0
run_case 'checksum tile read recovers' 1 "$tile_error" 2 0
run_case 'forwarded checksum read recovers' 1 \
  'verifying module: reading http://127.0.0.1:8080/sumdb/sum.golang.org/tile/8/1/955: unexpected EOF' 2 0
run_case 'persistent transport failure stops after three attempts' 3 "$tile_error" 3 17
grep -Fq -- "$TOOL failed after 3 attempts" "$STATE/output"
run_case 'checksum mismatch takes priority over a transport error' 1 "$lookup_error"$'\n'"$mismatch" 1 17
run_case 'unknown checksum error is not retried' 1 \
  'verifying module: reading https://sum.golang.org/lookup/example.org/tool@v1.0.0: 404 Not Found' 1 17
run_case 'module proxy transport error is not retried' 1 \
  "reading https://proxy.golang.org/example.org/tool/@v/v1.0.0.zip: $stream_error" 1 17
run_case 'deterministic install error takes priority over a transport error' 1 \
  'go: cannot find package example.org/cmd/tool'$'\n'"$tile_error" 1 17
