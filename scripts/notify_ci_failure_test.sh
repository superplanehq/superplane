#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
temporary=$(mktemp -d)
trap 'rm -rf "$temporary"' EXIT
mkdir "$temporary/bin"
cat > "$temporary/bin/curl" <<'CURL'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' request "$@" >> "$REQUESTS"
while [ "$#" -gt 0 ]; do
  if [ "$1" = --data-binary ]; then
    cp "${2#@}" "$PAYLOAD"
  fi
  shift
done
exit "${CURL_EXIT_CODE:-0}"
CURL
chmod +x "$temporary/bin/curl"
export PATH="$temporary/bin:$PATH"
export REQUESTS="$temporary/requests" PAYLOAD="$temporary/payload.json"
export SUPERPLANE_CI_WEBHOOK_URL=https://example.com/ci-failures
export SUPERPLANE_CI_WEBHOOK_TOKEN=test-token
export SEMAPHORE_PIPELINE_ID=11111111-1111-4111-8111-111111111111
export SEMAPHORE_WORKFLOW_ID=22222222-2222-4222-8222-222222222222
export SEMAPHORE_GIT_SHA=0123456789abcdef0123456789abcdef01234567

# Only a failed main branch pipeline sends a request, even if secrets are absent.
for result in passed canceled stopped; do
  SEMAPHORE_GIT_REF=refs/heads/main SEMAPHORE_PIPELINE_RESULT="$result" \
    SUPERPLANE_CI_WEBHOOK_TOKEN= bash "$root/scripts/notify_ci_failure.sh"
done
for ref in refs/heads/fix refs/pull/123/merge refs/tags/main; do
  SEMAPHORE_GIT_REF="$ref" SEMAPHORE_PIPELINE_RESULT=failed \
    SUPERPLANE_CI_WEBHOOK_TOKEN= bash "$root/scripts/notify_ci_failure.sh"
done
test ! -e "$REQUESTS"

export SEMAPHORE_GIT_REF=refs/heads/main SEMAPHORE_PIPELINE_RESULT=failed
if SUPERPLANE_CI_WEBHOOK_URL=http://example.com/ci-failures bash "$root/scripts/notify_ci_failure.sh" 2>/dev/null; then
  echo 'Expected an HTTP webhook URL to fail.' >&2
  exit 1
fi
test ! -e "$REQUESTS"

bash "$root/scripts/notify_ci_failure.sh"
test "$(grep -Fxc request "$REQUESTS")" = 1
grep -Fqx -- "$SUPERPLANE_CI_WEBHOOK_URL" "$REQUESTS"
headers=$(grep -Fx -A 1 -- --header "$REQUESTS")
grep -Fqx -- "Authorization: Bearer $SUPERPLANE_CI_WEBHOOK_TOKEN" <<< "$headers"
grep -Fqx -- 'Content-Type: application/json' <<< "$headers"
jq -e --arg commit "$SEMAPHORE_GIT_SHA" \
  --arg pipeline "$SEMAPHORE_PIPELINE_ID" --arg workflow "$SEMAPHORE_WORKFLOW_ID" '
  .type == "semaphore.pipeline.failed" and
  .repository == "superplanehq/superplane" and .branch == "main" and .result == "failed" and
  .commit_sha == $commit and .pipeline_id == $pipeline and .workflow_id == $workflow and
  .pipeline_url == ("https://superplanehq.semaphoreci.com/workflows/" + $workflow + "?pipeline_id=" + $pipeline)
' "$PAYLOAD" > /dev/null

# A failed delivery must remain visible to CI instead of reporting success.
if CURL_EXIT_CODE=22 bash "$root/scripts/notify_ci_failure.sh"; then
  echo 'Expected the failed webhook delivery to fail.' >&2
  exit 1
fi
if SUPERPLANE_CI_WEBHOOK_TOKEN= bash "$root/scripts/notify_ci_failure.sh" 2>/dev/null; then
  echo 'Expected missing authentication to fail.' >&2
  exit 1
fi
echo 'CI failure notification checks passed.'
