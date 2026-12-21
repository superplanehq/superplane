# Evaluate the review strategies

Use approved public code and an OpenAI API key with spending capacity.
Each manifest row contains an ID, local Git repository path, full base and head commit IDs, and optional reviewer input.
Use public Git mirrors and bare clones. Verify each commit before starting.
Keep answer keys, future patches and vendor findings outside reviewer inputs.
Store the manifest, outputs and model traces under an ignored private directory.

The runner accepts the same provider and model settings for both strategies.
The evaluation driver sends local Responses requests through a process on loopback.
It uses one ledger per output directory and caps total reserved and settled costs at $50.
Use the same output directory for every phase of this evaluation. A new directory starts a new ledger.
The driver keeps a reservation when it cannot determine billable usage.

```sh
python3 -B tools/reviewer/replay/run.py <runner> <manifest> <private-dir> \
  --phase pilot --limit 6 --strategy indexed --select 'cal.com4|sentry2|grafana9|discourse2|keycloak6'
```

Run both strategies with the pinned GPT-5.4 mini and GPT-5.4 snapshots. Supply the key through the environment or `--key-file`.
Compare `--context-ranking direct` and `--context-ranking graph` with the same model.
Choose the strategy by serious recall, subject to the useful comment precision floor.
Keep separate phases for variants. An existing result in the same phase, model, ranking and strategy is a resume marker.

## Freeze the final sample

Download the archive of [ReviewBench at the pinned commit](https://github.com/review-bench/ReviewBench/tree/64281f31df0863f584544d481463d9efe14d8dfb).
Run the freezer before tuning. It uses label severity to select at least 20 serious targets across 50 PRs.
The generated manifest contains only public revisions and intent. The corresponding labels stay in a separate file.

```sh
python3 -B tools/reviewer/replay/prepare.py <pinned-archive> <private-dir>/holdout
```

Fetch the two Git objects in each row from the mirror listed in the manifest.
If a commit is unavailable, record the review as incomplete. Count it in planned-case recall.
Use the public 50-case set for historical comparison and this holdout for the final serious-recall and precision thresholds.
Grade findings blind to the strategy. Match the same defect once. Grade useful new defects separately.
Record unsupported, duplicate and lost findings. Use paired uncertainty intervals by PR when reporting differences.

## Score the run

Create a grading CSV with columns `case,index,grade,target`. Index findings from zero.
Use `target` and the reference ID for a known hit. Use `extra` for an independently confirmed new defect.
Use `false`, `uncertain`, `low`, `duplicate` or `existing` for the remaining comments. Leave the target column empty for these grades and extras.

```sh
python3 -B tools/reviewer/replay/score.py <manifest> <labels> <run-dir> <grades.csv>
```

For a sequence of pushes, set the same `window` string on the ordered manifest rows.
Use one repository and merge base for the window. The driver uses independent state per strategy and stops a window on failure.
When selecting a subset, include every prior revision for each selected window.
