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
Each OpenCode pass has a 40-minute limit. Each Codex or Claude Code pass
has a 10-minute limit. The automation has a 90-minute limit. A second
pass uses the same route in a new session. Set provider spending limits
to control API charges.

### Configure the review

Edit the [shared automation](../../.superplane/automations/review-pull-request.yaml)
to change the review policy. The first Bash step collects possible
defects. The second step checks each claim against the source and checks
previous findings against the current commit. It skips the model call
when there is nothing to verify. Both steps run RoboRev without GitHub
credentials. The final step publishes the verified results.

The worker supplies the [review scripts](../../pkg/components/runner/review)
with the task. Deploy the API and workers before you sync the automation.
The GitHub App needs write access to Checks and Pull requests. The
runner token needs pull request write access. Keep the check optional
until you verify delivery on the installation.

### Read or repeat a review

A linked pull request starts a review when it opens, reopens, leaves
draft status, or receives commits. To review the same commit again,
run **Review pull request** from its SuperPlane task. Runs for one pull
request execute in sequence. Other pull requests can run concurrently.

Open **SuperPlane / Code review** on the assessed commit. A successful
check means the review completed with no active defects. A failed check
shows active P0, P1, and P2 counts or explains why the review is incomplete.
Follow the run link for details. If the check is missing, inspect the
check step for a GitHub App permission error.

The reviewer posts only new inline defects. It leaves the PR description
unchanged. A clean run adds no conversation items. A verified fix can
resolve an unchanged thread that the bot started and nobody replied to.
A clean model response alone cannot resolve a thread. The reviewer
respects human dismissals and leaves discussions open. A verified fix
clears the defect from the check even if the discussion stays open.

Both [SuperPlane](../../.superplane/super.yml) and
[Codex](../../.superplane/codex.yml) disable automatic fixes for
SuperPlane reviews. Ask the feedback agent to fix a specific finding
when necessary. The reviewer never pushes changes.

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
