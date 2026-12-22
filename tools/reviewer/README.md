# Review pull requests with RoboRev

The shared Factory automation uses RoboRev v0.79.0 in local mode. Its
Linux AMD64 and ARM64 downloads use pinned checksums. The runner needs
HTTPS access to GitHub release assets and the configured model endpoint.

The review uses the model and credentials from the Factory agent. It
uses Codex CLI for OpenAI, Claude Code for Anthropic, and OpenCode for
hosted, OpenRouter and supported custom endpoints. SDK-only Cursor tasks
report a configuration error. A direct Codex run requires a Linux runner
that supports the Codex sandbox. All agent routes request high reasoning
and allow ten minutes per review. Use provider spending controls to
bound API charges.

The automation reviews the current head against its merge base. It
publishes one GitHub review with actionable P0–P2 findings. A clean run
updates checks and status without posting comments. A failed run marks
the review incomplete.

Both [SuperPlane](../../.superplane/super.yml) and
[Codex](../../.superplane/codex.yml) keep Address PR feedback enabled.
The GitHub App must have pull request write access and commit status
permissions. The feedback trigger authenticates the review author and
binds the batch to its head. The fixer checks the findings and pushes
at most one signed-off fix commit per batch. Forks and review fix commits
receive review feedback without starting another fix. The automation
leaves earlier review threads available for the maintainers.

Run a manual review in a test factory before syncing production
configuration. Confirm the configured agent can use its selected
model, including for a subscription route. The quality benchmark used
RoboRev commit `a46595b`, Codex CLI 0.153.2 and GPT-5.4 High. The pinned
release, runner CLI and inherited model can differ from that benchmark.

Sync both factory configurations and let active reviews finish before
you update runners to a release that removes the built-in reviewer.
