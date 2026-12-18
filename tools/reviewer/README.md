# Review committed changes

Use this tool for private evaluation. It reads Git objects and returns
new findings as a JSON array. It does not post comments or run PR code.
Keep human review and CI in place. In a replay of ten held-out PRs, the
graph-assisted prototype found only one of seven known defects.

## Run a review

Use Git and Python 3.9 or later on Linux or macOS. Build from a trusted
SuperPlane checkout. Keep the program, inputs and state outside the
repository under review. Set `OPENAI_API_KEY` through your secret store
for the built-in adapter. Only send code that the provider may process.

```sh
umask 077
run=$(mktemp -d)
mkdir -p "$run/app/reviewer"
cp tools/reviewer/{__init__,context,model,review}.py "$run/app/reviewer/"
python3 -I -m zipapp "$run/app" -m reviewer.review:main -o "$run/review.pyz"
printf '%s\n' '{"intent":"Preserve the destination after login."}' > "$run/input.json"
python3 -I "$run/review.pyz" --repo /path/to/repo --base origin/main --head HEAD \
  --input "$run/input.json" --state "$run/state.json" --scope 'owner/repo#123' \
  > "$run/findings.json" 2> "$run/events.jsonl"
```

Check the exit status before you read the result. A failure leaves the
review cursor unchanged. Each finding has a priority, title, file,
one-based start and end lines, description and optional suggestion text.
`[]` means no new findings. It does not mean that the PR is safe.
Diagnostics on stderr include skipped files, usage, timing and estimated
cost when available. Keep all artifacts private.

- The default threshold includes P0 through P2. Use `--threshold P3` for minor defects.
- Use `--model` with a Responses model that supports reasoning and strict JSON
  schemas. The default effort is `medium`. The default `--max-tokens` value
  is 200000. Input estimates cannot enforce a hard spending limit.
- Omit `--state` for an independent review. Use `--dry-run` to read state
  without advancing it. Both options can incur charges.
- Reuse the state file and scope for one PR. Keep the previous commit
  available. The first review starts at the merge base. Later reviews
  inspect the delta from the saved head. A repeat at the same head returns
  `[]`. Use `--dismiss ROOT` with a root from `issues` in the state file.
  Start fresh when you change the review policy or target branch.
  Use new state after a history rewrite or a change to the merge base.

The reviewer checks proposed defects against source excerpts, changed
lines and prior findings. It skips private paths, binary files, empty files,
deleted files and nonregular files. Coverage of removals and large changes is
limited. Redaction is best effort. Exclude sensitive material from all inputs.
Treat model output as untrusted text. Never apply suggestions automatically.

## Supply context or a runner

The optional input file accepts up to 6000 characters of intent and an
optional code graph. A trusted caller can supply Markdown from the
[PR-Agent graph builder](https://github.com/The-PR-Agent/pr-agent/tree/4cde855327df6ae430543c3a4f69e126844d9325/scripts/review_context)
or another source. Use the full commit IDs from the artifact and at most
48000 characters of text. Set `base` to the merge base for a new review
or to the saved head for an incremental review.

```json
{
  "intent": "Preserve the destination after login.",
  "context": {"base": "<comparison SHA>", "head": "<head SHA>", "text": "<graph Markdown>"}
}
```

The CLI checks both IDs before it sends the graph to either review stage.
The caller must verify artifact provenance and filter sensitive paths.

Start the runner with Python isolated mode (`-I`). Add only the trusted
package parent to its import path. Use `from reviewer import review` and
call `review.run(argv, executor=execute)`. The callable receives
a `model.Task` with instructions, JSON evidence, output schema, output
token limit and effort. Return a `model.Completion` with structured data,
model name and token counts. Keep tools disabled. The runner owns provider
selection, credentials and quota. Live Factory routing is outside this CLI.

Serialize jobs per PR. On ephemeral runners, restore trusted state and
persist it with the findings only if the PR head is still current.
The local lock cannot coordinate different machines.

Run offline tests with `python3 -B -m unittest discover -s tools/reviewer`.
