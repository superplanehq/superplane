#!/usr/bin/env bash
set -euo pipefail

# Send one event after all jobs finish. PRs and tags must not create repair tasks.
if [ "${SEMAPHORE_GIT_REF:-}" != refs/heads/main ] || [ "${SEMAPHORE_PIPELINE_RESULT:-}" != failed ]; then
  exit 0
fi

: "${SUPERPLANE_CI_WEBHOOK_URL:?Configure the superplane-ci-failures Semaphore secret}"
: "${SUPERPLANE_CI_WEBHOOK_TOKEN:?Configure the superplane-ci-failures Semaphore secret}"
: "${SEMAPHORE_PIPELINE_ID:?SEMAPHORE_PIPELINE_ID is required}"
: "${SEMAPHORE_WORKFLOW_ID:?SEMAPHORE_WORKFLOW_ID is required}"
: "${SEMAPHORE_GIT_SHA:?SEMAPHORE_GIT_SHA is required}"

case "$SUPERPLANE_CI_WEBHOOK_URL" in
  https://*) ;;
  *) echo 'The SuperPlane webhook URL must use HTTPS.' >&2; exit 1 ;;
esac

payload=$(mktemp)
trap 'rm -f "$payload"' EXIT
jq -n \
  --arg pipeline "$SEMAPHORE_PIPELINE_ID" \
  --arg workflow "$SEMAPHORE_WORKFLOW_ID" \
  --arg commit "$SEMAPHORE_GIT_SHA" \
  '{
    type: "semaphore.pipeline.failed",
    repository: "superplanehq/superplane",
    branch: "main",
    result: "failed",
    pipeline_id: $pipeline,
    workflow_id: $workflow,
    commit_sha: $commit,
    pipeline_url: ("https://superplanehq.semaphoreci.com/workflows/" + $workflow + "?pipeline_id=" + $pipeline)
  }' > "$payload"

# Delivery can repeat after a timeout. The automation deduplicates by pipeline URL.
curl --fail --show-error --silent --retry 3 --retry-all-errors \
  --connect-timeout 10 --max-time 30 \
  --header "Authorization: Bearer $SUPERPLANE_CI_WEBHOOK_TOKEN" \
  --header 'Content-Type: application/json' \
  --data-binary "@$payload" --output /dev/null \
  "$SUPERPLANE_CI_WEBHOOK_URL"
echo 'Sent the failed pipeline to SuperPlane.'
