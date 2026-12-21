# Indexed reviewer validation

December 21, 2026

The indexed strategy is available through the CLI and the Factory automation. The classic strategy remains the default under the agreed release gate.

## Live evaluation

The read-only pilot planned 20 runs across five frozen public PRs, two model snapshots and two reviewer strategies. It completed zero reviews. A direct request confirmed HTTP 429 with provider code `api_key_spend_limit_exceeded`. The pilot therefore has no measured recall, precision or F-score. Failed calls do not count as silent reviews.

The 50-case public manifest and its historical annotations remain available for replay. The frozen ReviewBench holdout contains 50 distinct repositories and 27 high-severity reference findings. Its labels stay separate from model inputs. The release targets remain 41/50 on the public cases, at least 11/15 critical public targets, at least 80% serious recall and at least 75% useful-comment precision on the holdout.

## Offline evidence

The scripted probe replayed eight source locations selected in the earlier SuperPlane study. It checked for exact source lines at their recorded paths in discovery evidence. This is a small diagnostic sample and does not establish defect detection quality.

| Reviewer | Locations supplied | Median scripted elapsed time |
| --- | ---: | ---: |
| Classic | 4/8 | 8.18 s |
| Indexed, direct ranking | 4/8 | 7.36 s |
| Indexed, graph ranking | 4/8 | 7.61 s |

Both indexed rankings missed the callback property writer, two activity producer lines and the dispatch lookup. These results provide no evidence of improved discovery coverage on this small sample. Direct ranking is the indexed default. Graph ranking remains available for matched evaluation.

On the isolated fleet case, an indexed run before the final ranking adjustment built the index in 0.65 seconds and took 6.58 seconds including Git reads and scripted discovery. Peak resident memory was about 131 MiB on this host. Concurrent replays ran slower. These measurements exclude provider latency.

## Functional checks

The reviewer, automation and GitHub pull request component suites passed 516 tests. Lint and the application build passed. The runner built for Linux amd64 and arm64 with CGO disabled.

The full backend suite encountered database-dependent package failures. A focused authorization run confirmed that the test database lacked `organizations.cli_workspace_onboarding`. The documented test database migration command then reported missing migration version `20261216210911`. Database setup needs repair before the full suite can be rerun.

**Release decision.** Retain the opt-in release. A funded model route is required to establish the competitive score, choose a ranking strategy using real findings and qualify the new reviewer as the default.
