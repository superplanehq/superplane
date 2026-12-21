# SuperPlane Reviewer

`runner review` checks committed changes in a Git repository. It proposes
defects, then asks a fresh model session to check each claim against the
source, callers, and earlier findings. The Go command accepts a finding
only when the verifier cites an exact line in the change. The command
does not publish reviews or change the checkout.

## Run in Factory

Use the [review automation](../../.superplane/automations/review-pull-request.yaml)
as an example. To run the command without publication, use a script step
in a v2 automation with a checked-out repository and a fetched base ref.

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

## Review and fix a pull request

1. The review automation checks the current PR head. It updates one
   summary comment and submits one GitHub review for all new P0–P2
   findings. If GitHub rejects an inline location, the automation puts
   the findings in the review body. A clean review has no inline comments.
2. Set `with.pr_feedback.fix_superplane_reviews: true` on
   `@superplane/pr-discussion` to start a separate run on review submission.
   The trigger checks the connected GitHub App, batch marker, repository,
   and head. It deduplicates deliveries for the same batch. A copied tag
   from another user cannot start a SuperPlane review fix.
3. The fixing agent checks all eligible findings together. It skips
   incorrect or stale suggestions. It pushes at most one signed-off commit
   for confirmed changes and posts a completion summary. A changed PR head
   stops publication. Forks and automatic fix commits get verification
   only. The next review can resolve threads with evidence of a fix.

Both [super.yml](../../.superplane/super.yml) and
[codex.yml](../../.superplane/codex.yml) opt in. Codex also accepts
Greptile feedback. Deploy the updated runner, API, and workers before
syncing either configuration. Use a private dry run first. The publishing
automation writes GitHub comments, reviews, status, and task checks.
Its summary contains public finding history encoded as JSON in Base64.
Concurrent GitHub submissions can race. The fixer deduplicates the batch
even if GitHub receives two submissions.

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
  base. Later runs check changes since the saved head. After an incomplete
  indexed review, the next head uses the earlier comparison point so it
  can revisit missed changes. A repeat at the same head returns `[]`.
  Keep the earlier commits available. Start fresh after a history rewrite
  or a change to the merge base or review policy.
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
later reviews. If the state has `pending_from`, use that ID instead of the
saved head. The command checks both IDs before sending the graph.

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

## Try indexed review

Use `--strategy indexed` to try structural code retrieval and additional review passes.
The reviewer reads committed Git objects. It follows references through an in-memory index and supplies only selected excerpts to the model.
It can make a second verification request for a finding when it needs more evidence.

```sh
runner review --repo repo --base origin/main --strategy indexed --dry-run
```

Use `--max-tokens 400000` for a large review. Use separate state files for strategy comparisons.
Use `--context-ranking graph` with indexed review to compare graph ranking with direct ranking.
The classic strategy is the default while competitive evaluation is pending.

In Factory, set `strategy: indexed` on the review automation. Its reviews use the verification marker and cannot start automatic review fixes.
The summary shows open findings and coverage limits. A successful source review can still have unresolved defects.

For GitHub CI annotations, set `diagnostic_app_id` to the numeric ID of a trusted CI App.
The Factory GitHub connection requires Checks read access.
For Semaphore or other CI, a trusted caller can pass the following optional object under `--input`.
Use the merge base and reviewed commit SHA. List a check in `base_checks` only when baseline evidence for it is complete.

```json
{
  "diagnostics": {
    "base": "<merge-base commit>",
    "head": "<reviewed commit>",
    "base_checks": ["TypeScript"],
    "before": [],
    "after": [
      {"check": "TypeScript", "code": "TS2550", "file": "src/example.ts", "line": 17, "message": "Property does not exist on this type."}
    ]
  }
}
```

Read the [evaluation guide](replay/README.md) before running a paid comparison.
