# Review pull requests with RoboRev

The shared Factory automation uses RoboRev v0.79.0 in local mode. Its
Linux AMD64 and ARM64 downloads use pinned checksums. The runner needs
HTTPS access to GitHub release assets and the configured model endpoint.

The review uses the model and credentials from the Factory agent. It
uses Codex CLI for OpenAI, Claude Code for Anthropic, and OpenCode for
hosted, OpenRouter, and supported custom endpoints. A direct Codex run
requires a Linux runner that supports the Codex sandbox. These routes
request high reasoning.
OpenCode has a 40-minute review limit. Codex and Claude Code each have a
10-minute limit. The automation has a 50-minute limit to allow time for
checkout, setup, and publication. Set provider spending limits to control
API charges.

Grok Build uses the task's Cursor subscription proxy, selected model,
and variant. The SDK receives bounded, redacted diff batches and related
source lines. It has no checkout or tools. Grok Build posts review findings
for human action. It does not start automatic fixes or resolve threads.

The automation reviews the current head against its merge base. The GitHub
App submits a review for each pull request, head, and base. The review records
all open P0–P2 findings, even when there are no new inline comments. A retry
of the same comparison reuses the submitted review and skips the model.

Both [SuperPlane](../../.superplane/super.yml) and
[Codex](../../.superplane/codex.yml) keep Address PR feedback enabled.
The GitHub App must have pull request write access to publish findings.
The automation does not use GitHub commit statuses. The feedback trigger
authenticates the review author and binds the batch to its head. The fixer
checks the findings and pushes at most one signed-off fix commit per batch.
New P0–P2 findings can start another fix on the same pull request.
After 10 consecutive automatic fixes, RoboRev still reports findings.
A commit without the review batch trailer resets the limit. Forks and
reviews with only repeated findings do not start automatic fixes.

RoboRev checks open threads from the current series of automatic fixes.
Each eligible batch gets a share of the patch space. RoboRev must use an
`L` citation from the finding's fix batch and explain how it fixes the
problem. The cited line can be in another file. Later reviews can cite
that line if it survives subsequent fixes, even if its line number changes.

The automation checks the latest pull request and thread before it
resolves a finding. It leaves human comments, threads with replies,
and uncertain findings open. A clean review alone does not resolve a
thread.

Update the Address PR feedback built-in before you sync the new review
automation. Older versions reject all fixes after the first round.

Run a manual review in a test factory before syncing production
configuration. Confirm the configured agent can use its selected
model, including for a subscription route. The quality benchmark used
RoboRev commit `a46595b`, Codex CLI 0.153.2 and GPT-5.4 High. The pinned
release, runner CLI and inherited model can differ from that benchmark.

## Migrate custom review steps

Before you update, find custom automations that call `runner review` or
`$SUPERPLANE_TASK_DIR/bin/runner review`. For pull request reviews, replace
the custom step with the shared `review-pull-request.yaml` automation.
Select the same agent model and credential source, then run a manual review
in a test factory. The shared automation publishes a GitHub review. It
does not provide the old command's JSON output, dry-run mode, or state file.
Update scripts that depend on those outputs before you upgrade.

Deploy API and worker support for the Grok Build route before you sync the
new review automation. Sync both factory configurations. Let active built-in
reviews finish before you deploy a runner that removes the old command.
