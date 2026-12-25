# SuperPlane Reviewer

`runner review` checks committed changes in a Git repository. It proposes
defects, then asks a fresh model session to check each claim against the
source, callers, and earlier findings. The Go command accepts a finding
only when the verifier cites an exact line in the change. The command
does not publish reviews or change the checkout.

## Run in Factory

To run the built-in command in Factory, use a script step in a v2
automation with a checked-out repository and a fetched base ref.

```yaml
agent:
  enable_reviewer: true
  skip_setup_commands: true
steps:
  - name: Review committed changes
    bash: |
      "$SUPERPLANE_TASK_DIR/bin/runner" review --repo repo --base origin/main --dry-run
```

Factory selects the task model, credentials, and funding source. Set
`agent.model` to select another model available to that workspace.
Subscription tasks use the assigned member's connection. The reviewer
uses Codex, Claude Code, Grok Build, OpenRouter, or a configured custom
endpoint. SuperPlane quota uses the hosted OpenRouter route. A model must
return structured JSON and token usage. The task fails if it cannot use
the selected route. It does not switch accounts or use the local adapter.

The runner uses the existing Node.js authentication and usage helpers.
Each stage starts in a private directory without the checkout, GitHub
credentials, project tools, or a previous conversation. The reviewer sends
source excerpts to the selected provider. Only review code that the
provider may process. Redaction is a precaution. Exclude sensitive inputs.

## Review pull requests with RoboRev

The shared Factory automation uses RoboRev v0.79.0 in local mode. Its
Linux AMD64 and ARM64 downloads use pinned checksums. The runner needs
HTTPS access to GitHub release assets and the configured model endpoint.

The review uses the model and credentials from the Factory agent. It
uses Codex CLI for OpenAI, Claude Code for Anthropic, and OpenCode for
hosted, OpenRouter, and supported custom endpoints. SDK-only Cursor tasks
report a configuration error. A direct Codex run requires a Linux runner
that supports the Codex sandbox. All agent routes request high reasoning.
OpenCode has a 40-minute review limit. Codex and Claude Code each have a
10-minute limit. The automation has a 50-minute limit to allow time for
checkout, setup, and publication. Set provider spending limits to control
API charges.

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

## Run locally

Use the runner binary from this revision and a trusted Git clone.
Set `OPENAI_API_KEY` in the environment for the local Responses adapter.
Keep the output directory outside the checkout.

```sh
umask 077
run=$(mktemp -d)
printf '%s\n' '{"intent":"Preserve the destination after login."}' > "$run/input.json"
runner review --repo /path/to/repo --base origin/main --head HEAD \
  --input "$run/input.json" --state "$run/state.json" --scope 'owner/repo#123' \
  > "$run/findings.json" 2> "$run/events.jsonl"
```

Check the exit status before reading the result. Stdout contains only a
JSON array. Each finding has a priority, title, file, one-based start and
end lines, description, and suggestion. An empty array means there are
no new findings. Earlier findings can still be open. Stderr reports file
coverage, usage, timing, and estimated cost when available.

- The default threshold is P2. Use `--threshold P3` to include minor defects.
- Local runs accept `--model` and `--effort`. The default model is
  `gpt-5.4-2026-03-05`. The default effort is `medium`.
- The default `--max-tokens` value is 200000. The estimate before each
  call cannot enforce a hard spending limit. Dry runs can incur charges.
- Omit `--state` for an independent review. Use `--dry-run` to read state
  without saving it. Use `--dismiss ROOT` with a root from the state file.
- Keep one state file and scope per PR. The first run starts at the merge
  base. Later runs check changes since the saved head. A repeat at the
  same head returns `[]`. Keep the earlier commit available. Start fresh
  after a history rewrite or a change to the merge base or review policy.
- The reviewer skips private paths, binary files, empty files, deleted
  files and nonregular files. Large patches can exceed the context limit.

## Supply additional context

The optional input accepts up to 6000 characters of intent. A trusted
caller can supply up to 48000 characters of Markdown from the
[PR-Agent graph builder](https://github.com/The-PR-Agent/pr-agent/tree/4cde855327df6ae430543c3a4f69e126844d9325/scripts/review_context)
or another source. Check its origin and filter sensitive paths first.

```json
{
  "intent": "Preserve the destination after login.",
  "context": {"base": "<comparison SHA>", "head": "<head SHA>", "text": "<graph Markdown>"}
}
```

Use the full merge base ID for the first review and the saved head ID for
later reviews. The command checks both IDs before sending the graph.

Go callers can inject a `reviewer.Executor` into `reviewer.Run` for offline
replay. Run the offline suite with `make test PKG_TEST_PACKAGES=./pkg/reviewer`.

## Check how the reviewer uses evidence

Discovery looks for the nearest declaration above each edit and calls
on edited lines. Verification searches again for identifiers from the
proposed findings. Each search shares up to 12 short excerpts across
up to 12 identifiers. It skips matches already visible in the patch or
source excerpts. It excludes dependency directories from the search.

The search can miss aliases, short names and implementations in other
languages. It can also match an unrelated name. The verifier must check
the actual execution path before it reports a defect.

For a claim that depends on another file or function, discovery supplies
a second location. The verifier must quote a line from that location.
The runner checks the quote against the source it sent from the reviewed
commit. The second quote must match the specified line exactly.
The model identifies which claims need this evidence. A matching quote
alone cannot prove that the failure occurs.

For a long quote, the reviewer also checks the lines immediately before
and after the cited range. It accepts only a unique match in eligible
changed lines. It uses the matched line for the review. Within a batch,
the reviewer merges repeated descriptions at the same location and
keeps the highest verified priority. Distinct issues can share a line.

Use `--trace` for a private evaluation. Stderr includes each candidate
index, cause ID, source locations and outcome. For example, a verifier
can return `insufficient_context`. The runner records `invalid_support`
if it cannot confirm the second quote. Keep these diagnostics private.
The trace excludes source quotes and model explanations.

To evaluate a change, use the same base, head, model, effort and token
budget for both versions. Start with separate state files. Replay later
commits in order. Keep the expected findings outside the input. Check
each extra finding against callers, guards and tests at the reviewed
commit. Record failed commands separately from empty reviews. Repeat
the comparison because model responses can vary.

To extend source retrieval, add the language's file patterns in
`gitRepo.references` and its declaration syntax in `changedSymbol`.
Use an offline executor test with an unchanged consumer. Check both
the defect and the case where a guard prevents the failure.
