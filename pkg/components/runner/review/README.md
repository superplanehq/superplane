# Review pull requests with RoboRev

The shared Factory automation uses RoboRev v0.79.0 in local mode.
Each task downloads the Linux AMD64 or ARM64 archive once and checks
its pinned checksum before each use. The runner needs
HTTPS access to GitHub release assets and the configured model endpoint.

The review uses the model and credentials from the Factory agent. It
uses Codex CLI for OpenAI, Claude Code for Anthropic, and OpenCode for
hosted, OpenRouter, and supported custom endpoints. SDK-only Cursor tasks
report a configuration error. A direct Codex run requires a Linux runner
that supports the Codex sandbox. All agent routes request high reasoning.
Each OpenCode pass can take up to 40 minutes. Each Codex or Claude Code
pass can take up to 10 minutes. All passes share 45 minutes of the
50-minute automation. This leaves five minutes for runner setup and
publication. Verification uses the same route in a new session.
The reviewer accepts introductory text before a single JSON report.
If the model returns invalid JSON or omits a decision, the reviewer
retries that pass once within the remaining time. A second invalid
response stops the review before publication.

## Configure the review

Open **Review pull request**. Select **Collect findings** to edit which
bugs to find. Select **Verify findings** to edit what evidence to require,
how to describe each bug, and when to mark an earlier finding as fixed.
Edit the bullets under **Review rules** in each Prompt step. Keep the tool instructions
at the end. If you manage the workspace in Git, edit the two `prompt`
fields in the [example automation](../../../../pkg/automationspec/testdata/review-pull-request.yaml).

When the reviewer publishes a review check, its Prompt steps can use
only the review MCP tools. The runner keeps the GitHub App token out
of the Prompt agent environment. Use `{{ inputs.name }}` to include a
declared input. Other double braces in review rules remain literal.

Use a separate Prompt step for each RoboRev pass. Each step can start
only one type of pass.
Verification skips the RoboRev call when there is nothing to check.
Both passes run RoboRev without GitHub credentials. Claude receives only the supplied diff and evidence.
The wrapper disables file tools and starts in an empty directory.
The final Bash step publishes the verified results.

**Default minimum severity** starts at P2. Reviews include
P0, P1, and P2 defects. Choose P3 to include low severity defects.
The workspace input `with.minimum_severity` overrides this default.
The reviewer always checks previous findings.

See the [review commands and tools](../../../../docs/automation-sdk.md#pull-request-reviews)
for the Bash, JavaScript, and MCP interfaces. Installed automations that
pass instructions on standard input can still use the original script.

Use one check publisher per workspace. Keep the pull request
update trigger and the manual task trigger. The manual trigger lets
authorized users retry a review from the check.

The worker supplies the scripts in this directory with the task.
Deploy the API, UI, workers, and runner before you sync the
automation. The GitHub App needs write access to Checks and Pull requests.
The runner token needs Checks read access and Pull requests write access.
The runner checks the PR revision and the active check for the current
run before each write. GitHub processes these reads and writes separately.
Keep the check optional until you verify delivery on the installation.

To roll back, disable the review automation before you revert the
workers. Wait for active reviews to finish. Check the last published
verdict and reopen any incorrectly resolved discussions on GitHub.
A rollback does not undo earlier GitHub writes.

## Read or repeat a review

A linked pull request starts a review when it opens, reopens, leaves
draft status, changes its base branch, or receives commits. Runs for
one pull request execute in sequence. Other pull requests can run
concurrently. Each review starts a pending GitHub check, even when you
retry the same commit. A delivery retry updates the check for that run.

Open **SuperPlane / Code review** on the assessed commit.
New or reopened findings give the check a neutral result. The title
shows 🟠 and the active counts by priority. GitHub controls the check
icon. A clean review succeeds even if earlier findings remain open.
A cancelled or superseded review ends with a neutral result.
A failed check means the review failed or returned an invalid report.
If the check is missing, inspect the check step for a GitHub App
permission error.

- Select **View in SuperPlane** to open the linked task with the
  review expanded. If the run has no linked task, the run inspector
  opens instead.
- Select **Retrigger** and confirm the action to review the latest
  commit on this pull request. This action requires manual start
  access. It does not start reviews for other pull requests on the task.

The reviewer compares each candidate with previous findings by cause.
A change to the wording or line number does not establish a new defect.
The reviewer groups new inline defects in one review without a
preamble. It leaves the PR description unchanged. A clean run adds
no conversation items. The reviewer resolves its own threads after it
verifies a fix, even if someone replied. A clean model response alone
cannot resolve a thread. A verified fix clears the defect from the
check even if the discussion stays open.

The reviewer records its resolutions in a hidden marker on the first
comment. If someone reopens a marked thread, the reviewer leaves it
open on later runs. GitHub does not identify who reopened the thread
in the review query. This protection also applies to other tools.
If the marker edit fails, a retry can repair the marker while the
thread is still resolved. If someone reopens it before that repair,
GitHub does not identify the earlier resolution.
The reviewer retries a skipped resolution on the verified commit or
after it confirms the fix on a later commit.

The reviewer respects human dismissals. If a defect returns, it reuses the
discussion. It can reopen a thread only if it resolved that thread.
The verifier checks previous fixes even when other changes accompany
a regression. It can cite an addition or a removal in the current
diff to reopen a thread. For a deletion or a move, it records
the file, commit, and line before it reopens the discussion. Each
run uses the Git diff to locate that line across pushes and rebases.
The review fails if it cannot load the necessary commit.

New inline findings require an added line. If a verified defect
has no such line, the check stays neutral and shows how many findings
have no inline comment. Open the run log to read those findings.

Both [SuperPlane](../../../../.superplane/super.yml) and
[Codex](../../../../.superplane/codex.yml) disable automatic fixes for
SuperPlane reviews. Ask the feedback agent to fix a specific finding
when necessary. The reviewer never pushes changes or starts a fix.

## Request a fix on GitHub

Mention the configured feedback agent (by default, `@superplaneagent`)
in a review thread to get a short reply in that thread. For a request
in the PR conversation or review body, the agent addresses the caller
by username. Automatic fixes never post a summary. Sync the managed
feedback automation after deployment to apply this behavior.
