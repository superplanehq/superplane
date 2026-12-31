# JavaScript steps and SDK

Custom automations support Bash, Prompt, and JavaScript steps. Steps run in the
order that you define. JavaScript runs as a Node ES module. Imports, top-level
`await`, and `fetch` are available. You do not need a `main()` function.

SuperPlane supplies `@superplane/sdk` and the run credentials. Do not install the
package or configure a token. The automation uses its existing workspace agent
configuration.

```yaml
apiVersion: v2
kind: Automation
name: Record a test result
triggers:
  - uses: manual
steps:
  - name: Run tests
    bash: npm --prefix repo test
  - name: Record result
    javascript: |
      import superplane from "@superplane/sdk";

      await superplane.artifacts.add({
        type: "markdown",
        title: "Test result",
        body: "All tests passed.",
        key: "test-result",
      });
      console.log("Saved the test result.");
  - name: Summarize
    prompt: Summarize the test results.
```

Each step requires a name and exactly one of `bash`, `prompt`, or `javascript`.
Bash and JavaScript steps accept `secrets`, a list of organization secret names.
Selected secrets are available to the entire run. JavaScript sees the same
environment variables as Bash, including available repository and PR values.
Use `process.cwd()` and the existing repository checkout location for files.
Custom automation steps do not support `working_directory`.

Place automation input references inside JavaScript strings. SuperPlane escapes
quotes, backslashes, newlines, and template expressions to preserve the input value.
Single quotes, double quotes, and backticks are supported:

```javascript
const title = "{{ inputs.title }}";
```

```yaml
apiVersion: v2
kind: Automation
name: Notify the team
triggers:
  - uses: manual
steps:
  - name: Send notification
    secrets: [SLACK_WEBHOOK_URL]
    javascript: |
      const response = await fetch(process.env.SLACK_WEBHOOK_URL, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ text: "Deploy finished" }),
      });
      if (!response.ok) throw new Error(`Notification failed: ${response.status}`);
```

`console.log` and `console.error` appear under the step name in live logs. An
uncaught exception fails the step and stops subsequent steps. The existing run
timeout and cancellation behavior apply.

## Permissions

The SDK uses the same tool handlers and backend permissions as runner MCP tools
and the task CLI. A method does not grant permission to use its operation.

- A task run can change its own task, labels, owner, checks, artifacts, and PRs. It can
  also find tasks and create new tasks.
- A workspace run can find, create, and import tasks. It can attach to or move
  eligible tasks that wait in the automation's stage after stage work passes.
  Pass `task` when you attach or move a task from a workspace run.
- Review candidates, reviewer requests, comments, PR closing, and PR merging
  require explicit `github_pull_request_tools` grants in the published automation.
  These operations apply to linked GitHub PRs. SuperPlane checks active grants
  on every request.

## SDK reference

```javascript
import superplane, { SuperPlaneError } from "@superplane/sdk";
```

The default export is a ready-to-use client. You do not need a constructor.
The named `SuperPlane` class remains available for existing scripts.

Methods return promises with the existing runner tool result objects. List
methods return objects such as `{ tasks: [...] }`, not bare arrays. Input field
names match the tool inputs, including `pull_request_id` and `expected_head_sha`.

| Method                                                                            | Inputs and result                                                                                                                                                                         |
| --------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `members.list()`                                                                  | Returns `{ members }` with user IDs, names, roles, GitHub logins, and open task counts.                                                                                                   |
| `tasks.list({ state, labels, limit })`                                            | Filter by state (`draft`, `open`, or `closed`) and any of the supplied label names. Pass one or more states. Returns `{ tasks }` with up to 100 tasks. |
| `tasks.get(input)`                                                                | Pass one selector: `task`, `pull_request` URL, PR `number` with optional `repository`, `commit`, or `origin`. Returns task details and stage information.                                 |
| `tasks.getCurrent()`                                                              | Returns details for the task identified by `SUPERPLANE_TASK_ID`, or `null` when the run has no task.                                                                                       |
| `tasks.create({ title, description, origin, labels })`                            | Supply a title. Description, HTTP(S) origin URL, and label names are optional. A matching draft or open task keeps its labels and returns `created: false`. |
| `tasks.listLabels({ search, limit, offset })`                                     | Search workspace labels by name. Returns `{ labels, total }` with up to 100 labels. Use `offset` to skip matches. |
| `tasks.updateLabels({ task, add, remove })`                                      | Supply at least one label name in `add` or `remove`. Returns `{ id, key, labels, added, removed }`. |
| `tasks.importPullRequest({ pull_request_url, line_id, owner_from_pr })`           | Workspace runs only. Requires a PR URL and line ID. Optional owner assignment uses the GitHub author, then assignees. Imports into Verify; returns task identity and `created`.           |
| `tasks.close({ task, result })`                                                   | Task runs close their own task and omit `task`. Result: `completed` (default), `rejected`, or `failed`. Workspace runs pass `task` to archive a task that their automation created. The task must have no running stage and no open pull request. Returns the task. |
| `tasks.move({ task, stage, next, previous })`                                     | Choose exactly one of stage key/name, `next: true`, or `previous: true`. Task runs omit `task`; workspace runs supply it. Returns task identity, `from_stage`, `stage`, and `state`.      |
| `tasks.attach({ task })`                                                          | Workspace runs only. Attaches the run to an eligible waiting task for its timeline. Attach before moving. Returns task details.                                                           |
| `tasks.suggestOwner({ paths })`                                                   | Optional repository-relative paths, up to 10. Returns members, current owners, and ranked code owners.                                                                                    |
| `tasks.assignOwner({ user, reason, only_if_unassigned })`                         | User ID or GitHub login is required. Optional reason and assignment guard. Returns assignment status and owners.                                                                          |
| `checks.list({ task })`                                                           | Optional task selector; defaults to `SUPERPLANE_TASK_ID`. Returns `{ checks }`.                                                                                                           |
| `checks.add({ checks })`                                                          | Adds up to 20 checks. Each requires `key`, `name`, `score`, `max_score`, `level`, and `reason`. Level: `positive`, `caution`, or `critical`. Returns `{ checks }`.                        |
| `checks.remove({ keys })`                                                         | Removes checks created through the runner tools. Returns `{ removed }`.                                                                                                                   |
| `artifacts.list({ type })`                                                        | Optional type: `link`, `markdown`, or `file`. Returns `{ artifacts }`.                                                                                                                    |
| `artifacts.get({ key, id, path })`                                                | Pass exactly one selector. Key/ID returns stored artifact content. Path reads a local task file using the existing tool result format, including image content blocks.                    |
| `artifacts.add(input)`                                                            | Requires type. Link: `url`; markdown: `body`; file: `path`, with optional video `posterPath`. Optional `title` and stable `key`. Returns the saved artifact result.                       |
| `artifacts.remove({ key, title })`                                                | Pass a key or title. Removes the matching artifact from this run's task.                                                                                                                  |
| `pullRequests.list()`                                                             | Returns `{ pull_requests }` linked to the run's task. Each PR includes its linked `id`.                                                                                                   |
| `pullRequests.open({ title, body, base, draft, directory })`                      | Requires title. Commits remaining changes with sign-off, pushes the branch, then opens or updates the PR. Directory defaults to `repo`. Returns the linked PR.                            |
| `pullRequests.listReviewCandidates({ pull_request_id })`                          | Returns `{ candidates, head_sha, state }`. Candidates are eligible human reviewers.                                                                                                       |
| `pullRequests.ensureReviewers({ pull_request_id, reviewers, expected_head_sha })` | Reviewers require `{ id, login }`. Requests missing reviews. Optional expected head protects the selection. Returns status, head SHA, requested reviewers, and already-covered reviewers. |
| `pullRequests.addComment({ pull_request_id, body })`                              | Adds a conversation comment. Returns `{ id, url }`.                                                                                                                                       |
| `pullRequests.close({ pull_request_id })`                                         | Closes without merging. Returns `{ state, changed }`.                                                                                                                                     |
| `pullRequests.merge({ pull_request_id, method, expected_head_sha })`              | Requires expected head and method: `merge`, `squash`, or `rebase`. Existing Factory checks and GitHub rules apply. Returns `{ merged, sha }`.                                             |

For the last five PR methods, omit `pull_request_id` only when the run identifies
the PR or the task has exactly one linked GitHub PR. For multiple linked PRs,
pass the ID returned by `pullRequests.list()`.

Artifact file paths start at `SUPERPLANE_TASK_DIR`, including relative paths.
File uploads support PNG, JPEG, WebP, WebM, and MP4, up to 100 MiB. Screenshots
and video posters retain the existing model inspection requirement. Reading an
image through JavaScript does not count as model inspection.

To read the current task:

```javascript
const task = await superplane.tasks.getCurrent();
if (task) console.log(task.key, task.title);
```

## Task labels

A run needs the label write permission to add or remove labels, including
when it creates a task. SuperPlane assigns this permission when the run starts.

Task details and task lists include `labels`. Each label has an `id` and a
`name`. Use names to filter tasks and change labels. Reuse matching names
from the workspace. A new name in `add` creates a label. Removing a label
from a task keeps the name available in the workspace.

Task runs and planning sessions omit `task` to update their own task or draft.
Workspace runs must supply a task ID, number, or key. They can update only
tasks that the same automation created. The runner cannot edit closed tasks.

```javascript
const { labels } = await superplane.tasks.listLabels({ search: "security" });
console.log(labels);
const change = await superplane.tasks.updateLabels({
  add: ["security", "dependency update"],
  remove: ["needs triage"],
});
console.log(change.key, change.added, change.removed);
```

Agents use `list_task_labels` and `update_task_labels` with the same inputs.
In a Bash step, repeat `--label`, `--add`, or `--remove` for multiple names.

```bash
superplane task label list --search security
superplane task label update --add security --add "dependency update" --remove "needs triage"
superplane task list --label security --label "dependency update"
```

## Workspace task creation

```yaml
apiVersion: v2
kind: Automation
name: Nightly dependency check
triggers:
  - uses: schedule
    config:
      cron: "0 6 * * 1-5"
steps:
  - name: Open a task
    javascript: |
      import superplane from "@superplane/sdk";

      const task = await superplane.tasks.create({
        title: "Update dependencies",
        origin: "https://example.com/reports/dependencies",
      });
      console.log(task.created ? `Created ${task.key}` : `${task.key} is already open`);
```

Created and imported tasks remain associated with the run in stage run history.
To import a PR, replace the SDK call with:

```javascript
const task = await superplane.tasks.importPullRequest({
  pull_request_url: "https://github.com/acme/api/pull/42",
  line_id: "YOUR_WORKSPACE_LINE_ID",
  owner_from_pr: true,
});
console.log(task.key);
```

## GitHub PR operations

This task automation requests one eligible reviewer and comments on the PR.

```yaml
apiVersion: v2
kind: Automation
name: Request a reviewer
github_pull_request_tools:
  - list_pull_request_review_candidates
  - ensure_pull_request_reviewers
  - add_pull_request_comment
triggers:
  - uses: manual
steps:
  - name: Request review
    javascript: |
      import superplane from "@superplane/sdk";

      const { candidates, head_sha } = await superplane.pullRequests.listReviewCandidates();
      if (candidates.length > 0) {
        await superplane.pullRequests.ensureReviewers({
          reviewers: [{ id: candidates[0].id, login: candidates[0].login }],
          expected_head_sha: head_sha,
        });
        await superplane.pullRequests.addComment({ body: "Requested a reviewer." });
      }
```

For a merge automation, grant `list_pull_request_review_candidates` and
`merge_pull_request`, then use the current head:

```javascript
const { head_sha } = await superplane.pullRequests.listReviewCandidates();
await superplane.pullRequests.merge({
  method: "squash",
  expected_head_sha: head_sha,
});
```

To close instead, grant `close_pull_request` and call
`await superplane.pullRequests.close()`.

## Errors

Failed calls throw `SuperPlaneError`. The `code` is `invalid_input`,
`unauthorized`, `forbidden`, `not_found`, `conflict`, `rate_limited`,
`provider_error`, `unavailable`, or `timeout`. HTTP failures also expose `status`.

`retryable` is true for rate limits, availability failures, and timeouts. The
SDK does not retry automatically. Before retrying a mutation, check whether it
already succeeded. This applies especially to comments and PR operations.

```javascript
import superplane, { SuperPlaneError } from "@superplane/sdk";

try {
  await superplane.tasks.move({ stage: "Done" });
} catch (error) {
  if (error instanceof SuperPlaneError && error.code === "conflict") {
    console.log(error.message);
  } else {
    throw error;
  }
}
```

## Installed integration connections

Select a ready organization connection in the automation settings, or reference its unique name in YAML:

```yaml
integrations:
  github:
    uses: engineering-github
  jira:
    uses: engineering-jira
  slack:
    uses: engineering-slack
  gitlab:
    uses: engineering-gitlab
```

Publication resolves each name within the organization and pins that connection.
Renames do not change published bindings. Update the YAML name before publishing again.
Deleting a connection does not switch existing automations to a replacement with the same name.
Select one connection per provider. Each selection enables all supported SDK actions that the connection permits.
Connection credentials stay on the server. Calls use the existing run token.

```javascript
import superplane from "@superplane/sdk";

const issue = await superplane.github.getIssue({ repository: "acme/api", issueNumber: "42" });
await superplane.github.createIssueComment({ repository: "acme/api", issueNumber: "42", body: "Checks passed." });
const created = await superplane.jira.createIssue({ project: "ENG", issueType: "Task", summary: issue.title });
const details = await superplane.jira.getIssue({ project: "ENG", issueKey: created.key });
console.log(details.key);
```

GitHub issue numbers use strings, matching the existing action inputs.
GitHub comments can target issues or pull request conversations.
Jira creation also accepts optional `description`, `assignee`, and initial `status`.
Jira reads accept optional `expand`.
These calls return the provider issue or comment object directly.
Unselected connections and revoked permissions fail with `SuperPlaneError`.
Existing `pullRequests` methods retain their separate task permissions and grants.

The action catalog supports 28 GitHub actions and all six Jira actions. It reuses
issue, comment, assignee, label, PR, review, release, check, status, deployment,
repository permission, and billing operations. Jira supports create, get, update,
delete, workflow discovery, and transitions. The editor completes method names,
inputs, and result fields from the same catalog.

```javascript
const updated = await superplane.jira.updateIssue({
  project: "ENG",
  issueKey: created.key,
  labels: [],
  notifyUsers: false,
});
const workflow = await superplane.jira.getWorkflow({ project: "ENG", issueKey: updated.key });
console.log(workflow.availableTransitions);
```

Omit optional update fields to keep their current values. Explicit `false` and
Jira empty lists are preserved. When a Jira project is supplied, the action checks
the issue's actual project before changing it. Input names and types match the
existing integration actions. Provider responses are returned directly, including
arrays and `null` when a PR search has no match. Unknown provider fields have the
TypeScript type `unknown`.

### Bash and prompt steps

The same selected connections work in Bash and prompt steps. Discover the actions
permitted for the current run, inspect their schemas, then call them with JSON:

```bash
superplane integrations list
superplane integrations describe github.createIssueComment
superplane integrations call github.createIssueComment --json \
  '{"repository":"acme/api","issueNumber":"42","body":"Checks passed."}'
superplane integrations call jira.updateIssue --file update.json
cat update.json | superplane integrations call jira.updateIssue --file -
```

Use either `--json` or `--file`. Calls write the provider result as JSON to stdout.
Failures write to stderr and exit with a nonzero status. Mutations are not retried.

Prompt agents receive named MCP tools such as `github_create_issue_comment` and
`jira_update_issue`, with typed input and output schemas. Discovery includes only
ready, selected connections with the required capability. Each call checks the
binding and permissions again. MCP structured results use `{ result: ... }` so
arrays and `null` also satisfy the MCP object contract.

Factory PR tools keep their separate task grants and merge checks. Bash supports:

```bash
superplane task pr review-candidates
superplane task pr ensure-reviewers --reviewers-file reviewers.json --expected-head-sha "$HEAD_SHA"
superplane task pr comment --body-file comment.md
superplane task pr close
superplane task pr merge --method squash --expected-head-sha "$HEAD_SHA"
```

`reviewers.json` contains selected reviewer identities, for example
`[{"id":123,"login":"reviewer"}]`. Each command accepts `--pull-request-id` when
needed. Raw `github.mergePullRequest` is not callable. Use the guarded task merge
method, CLI command, or MCP tool.

Other providers and actions that require canvas publication
state remain outside the catalog. This includes workflow dispatch,
waiting for checks, and managed PR review/check publications. The SDK does not
expose flow-specific planning, merge-confidence, or evidence-reporting methods.

### Pull request reviews

Set `agent.enable_reviewer: true` in a task automation with a linked
GitHub pull request. Use a supported workspace model and a repository
checkout. The [review automation](../.superplane/automations/review-pull-request.yaml)
shows the input defaults and triggers.

Open **Review pull request** and select a Prompt step. Edit the bullets
under **Review rules**. Each step sends its rules as plain text
in the `instructions` argument (up to 8192 characters). This argument
is required when the reviewer publishes a review check. Other review
automations can omit it to use their configured defaults.

1. **Collect findings** calls `start_review_collection` to identify possible defects.
2. **Verify findings** calls `start_review_verification` to check each defect
   and recheck previous findings against the current commit.
3. **Publish review** runs `superplane task review publish` in Bash.
   A change to the pull request invalidates the saved plan.

In each Prompt step, call `get_review_status` with `wait: true` until the
state is `completed` or `failed`. Each call waits up to 30 seconds. Stop
on failure. The SDK and MCP review tools cannot publish reviews.

In **Review settings**, set **Minimum severity** to P0, P1, P2 (default),
or P3. P0 is the most severe. The reviewer checks existing threads even
if you change the threshold.

Custom Bash steps can run `superplane task review collect` and
`superplane task review verify`. JavaScript steps can use
`await superplane.review.collect()` and `await superplane.review.verify()`.
These calls wait for completion. Set the `review_instructions` and
`verification_instructions` automation inputs to customize their rules.
Use `superplane task review status` or `await superplane.review.status()`
to read the latest stage and counts.

### Slack notifications and handoffs

Select a ready Slack connection under `integrations.slack`. Use Slack channel IDs
and keep Slack message timestamps as strings.

```javascript
import superplane from "@superplane/sdk";

const sent = await superplane.slack.sendTextMessage({ channel: "C012345", text: "Checks passed." });
const handoff = await superplane.slack.waitForButtonClick({
  channel: sent.channel,
  message: "Is the release ready?",
  buttons: [{ name: "Approve", value: "approve" }, { name: "Decline", value: "decline" }],
});
const status = await superplane.slack.getInteraction({ operationId: handoff.operationId });
console.log(status.state, status.value);
```

`waitForButtonClick` posts the message and returns its channel, timestamp, and
operation ID. `getInteraction` returns immediately. If the state is `pending`,
check again later in the same execution. Use `value` only if the state is
`completed`. The default timeout is one hour and cannot exceed the execution deadline.
`cancelInteraction` stops accepting clicks without deleting the Slack message.
Other terminal states are `timed_out`, `failed`, and `canceled`.

```bash
superplane integrations describe slack.sendTextMessage
superplane integrations call slack.sendTextMessage --json '{"channel":"C012345","text":"Checks passed."}'
superplane integrations call slack.getInteraction --json "{\"operationId\":\"$OPERATION_ID\"}"
```

In an MCP prompt, call `slack_send_text_message` with `{"channel":"C012345","text":"Checks passed."}`.
Use `slack_wait_for_button_click` to start a handoff. Pass its `result.operationId`
to `slack_get_interaction` to check the result.

| Use | Slack actions |
| --- | --- |
| Post or modify messages | `sendTextMessage`, `sendThreadReply`, `updateMessage`, `deleteMessage` |
| Find or read conversations | `listConversations`, `getConversation`, `getConversationHistory`, `getThreadReplies` |
| Link to a message | `getMessagePermalink` |
| Find users | `getUser`, `lookupUserByEmail` |
| Manage reactions | `getReactions`, `addReaction`, `removeReaction` |
| Manage files | `getFile`, `uploadFile`, `completeFileUpload`, `getFileUpload`, `cancelFileUpload` |
| Request a button click | `waitForButtonClick`, `getInteraction`, `cancelInteraction` |

Conversation lists, history, and replies accept `cursor` and `limit`.
Pass the returned `nextCursor` to fetch the next page. Slack may restrict thread
reads on public and private channels for bot tokens. Omit `text` or `blocks` to
keep that content. Pass `blocks: []` to clear the blocks. Text-only updates also
require `reactions:read` so SuperPlane can preserve existing blocks.

`uploadFile` accepts `filename`, `contentBase64`, and `length` in decoded bytes.
The decoded limit is 128 KiB. Pass the pending operation ID to `completeFileUpload`
to publish the file. Pass `channel` to share it, and `threadTs` to share it in a thread.
`getFileUpload` returns the state and Slack file ID. Cancel a pending upload before
completion starts to let Slack discard it. A completed upload cannot be canceled.
If Slack does not confirm a mutation, check Slack before trying it again.

**Rollout:** Update the public API and Slack callback handlers first. Update dispatch
workers and the UI so the runner catalog and editor use the same contracts.
Use runner images that support the existing renewable token protocol. Keep the existing
server-side `botToken` and `signingSecret` connection fields. No new environment
variables or deployment secrets are required. Add `files:read`, `files:write`,
`users:read.email`, `im:read`, and `mpim:read` to existing Slack apps before use.
Reauthorize the app and update the saved bot token if Slack issues a new one.
Keep Slack interactivity enabled for button callbacks.

### Turn a support thread into a Factory task

Use an internal Slack app and invite its bot to the support and private review
channels. Grant `channels:history` for public channels or `groups:history` for
private channels, and `chat:write` to post messages. Bind the connection under
`integrations.slack`. Test `getThreadReplies` with an existing thread that has
replies. If Slack denies access, check the bot's channel membership and scopes.

In a Backlog automation with a manual workspace trigger, use
`getConversationHistory({ channel, limit: 15 })` to find a parent message. Keep
its `ts` as a string and pass it as `threadTs` in the example. To read more pages
of history or replies, pass `nextCursor` as `cursor` with the same filters.

```js
import superplane from "@superplane/sdk";

const channel = "C012345";
const threadTs = "1700000000.000001";
const { messages } = await superplane.slack.getThreadReplies({ channel, ts: threadTs, limit: 15 });
const { permalink } = await superplane.slack.getMessagePermalink({ channel, ts: threadTs });
const task = await superplane.tasks.create({
  title: "Investigate the support report",
  origin: permalink,
  description: `Support thread: ${permalink}\nSlack channel: ${channel}\nSlack parent timestamp: ${threadTs}`,
});
console.log(`${task.key}: read ${messages.length} messages on the first page`);
```

Running intake again with the same permalink returns the existing draft or open
task. To use the conversation as evidence, summarize the relevant messages and
include the summary in the task description.

Start the task in Factory. Record the investigation with `artifacts.add` and
read it in the approval stage with `artifacts.get`. Disable auto-advance in that
stage. Post the summary in the review channel with `waitForButtonClick`. Poll
`getInteraction` in the same execution and check `clickedBy` against the allowed
Slack user IDs. On approval, use `tasks.move` to enter Implement. On rejection,
use `tasks.close({ result: "rejected" })`. For further investigation, move the
task back to the investigation stage. Leave the task waiting if the operation
times out or a user outside the allowlist clicks first.

After tests pass and `pullRequests.open` returns a review-ready PR, reply in the
original thread. Read `channel` and `threadTs` from the task description, and
use the returned PR URL as `pr.url`.

```js
await superplane.slack.sendThreadReply({ channel, threadTs, text: `A fix is ready for review: ${pr.url}` });
```

The permalink lookup also works from a Bash step:

```bash
superplane integrations call slack.getMessagePermalink --json '{"channel":"C012345","ts":"1700000000.000001"}'
```

In a Prompt step, call `slack_get_message_permalink` with the same fields and
read the URL from `result.permalink`.

### GitLab merge requests and CI

Select a ready GitLab connection under `integrations.gitlab`. Pass the GitLab
project ID and resource IDs as strings. Only projects available to that
connection can be used.

```javascript
import superplane from "@superplane/sdk";

const { project, pipeline } = await superplane.gitlab.runPipeline({ project: "42", ref: "main" });
const current = await superplane.gitlab.getPipeline({ project, pipeline });
console.log(current.status);
```

```bash
superplane integrations describe gitlab.runPipeline
started=$(superplane integrations call gitlab.runPipeline --json '{"project":"42","ref":"main"}')
status_input=$(jq -c '{project, pipeline}' <<< "$started")
superplane integrations call gitlab.getPipeline --json "$status_input"
```

In an MCP prompt, call `gitlab_run_pipeline` with `{"project":"42","ref":"main"}`.
Pass `result.project` and `result.pipeline` to `gitlab_get_pipeline`.
The start result contains the pipeline URL and its current GitLab status.
Check again if the pipeline is still running. Only `success` confirms success.
Use `retryPipeline` or `cancelPipeline` to request a change, then read the state again.

| Use | GitLab actions |
| --- | --- |
| Manage issues | `createIssue`, `getIssue`, `updateIssue`, `createIssueComment`, `updateIssueComment`, `addIssueLabel`, `listIssues` |
| Manage merge requests | `createMergeRequest`, `getMergeRequest`, `listMergeRequests`, `updateMergeRequest`, `getMergeRequestDiffs`, `listMergeRequestDiscussions`, `createMergeComment`, `addReaction` |
| Review and merge | `addMergeRequestReviewers`, `removeMergeRequestReviewers`, `markMergeRequestReadyForReview`, `approveMergeRequest`, `acceptMergeRequest` |
| Run or inspect pipelines | `runPipeline`, `getPipeline`, `getLatestPipeline`, `listPipelines`, `getTestReportSummary`, `retryPipeline`, `cancelPipeline`, `getPipelineMinutesUsage` |
| Inspect or control jobs | `getJob`, `listPipelineJobs`, `getJobLogs`, `getJobArtifacts`, `retryJob`, `cancelJob` |
| Record deployments | `createDeployment`, `createDeploymentStatus`, `getDeployment` |
| Manage releases | `createRelease`, `updateRelease`, `getRelease`, `deleteRelease` |
| Read or publish commit status | `getCommitStatus`, `publishCommitStatus` |

List actions accept `page` and `perPage`. The default page size is 20 and the
maximum is 100. Pass `nextPage` when present. GitLab can omit large diffs.
List responses that exceed 2 MiB fail; use a smaller page size.
Job logs return the first 128 KiB and indicate `truncated`. Job artifacts return
a base64 archive up to 512 KiB. Larger archives fail.

Omit update fields to keep their values. Issue and merge request labels append.
Pass an empty assignee list or release milestone list to clear that list.
Use `getJob` with the job ID that retry returns. Use `getMergeRequest` to check
merge state and `getDeployment` to check deployment state. If a mutation returns
an unclear result, read the current state before trying it again.

**Permissions and rollout:** Existing GitLab connections use the `api` scope
for reads and writes. The new actions do not require additional token scopes.
GitLab still checks project membership, visibility, protected branches and
environments, approval rules, and access to job artifacts. Use a project role
with permission to run CI jobs and manage releases, typically Developer or
higher. Project settings can require a higher role for cancellation or restrict
artifact access. Compute usage requires access to the configured namespace's
usage data.

Deploy the public API and Runner API with the updated catalog, then deploy
compatible dispatch workers, runner images, and editor assets. No new server
environment keys or secrets are required. See
[Runner tool credentials](contributing/runner-tool-credentials.md) for token renewal.

### Read and manage Sentry issues

Select a ready Sentry connection in the automation settings or YAML:

```yaml
integrations:
  sentry:
    uses: engineering-sentry
```

```js
import superplane from "@superplane/sdk";

const { items } = await superplane.sentry.listIssues({ query: "is:unresolved", limit: 5 });
if (items.length) {
  const { description, warnings } = await superplane.sentry.enrichIssue({ issueId: items[0].id });
  console.log(description, warnings);
}
```

```bash
superplane integrations describe sentry.listIssues
superplane integrations call sentry.listIssues --json '{"query":"is:unresolved","limit":5}'
```

In MCP, use `tools/list` to discover `sentry_list_issues`. Call it with
`{"query":"is:unresolved","limit":5}` and read the items in `result.items`.
Call `sentry_get_issue_event` with an `issueId` and `eventId` to read stack frames.

| Use | Sentry actions |
| --- | --- |
| Read alerts | `listAlerts`, `getAlert` |
| Manage alerts | `createAlert`, `updateAlert`, `deleteAlert` |
| Investigate issues | `listIssues`, `getIssue`, `enrichIssue`, `listIssueEvents`, `getIssueEvent` |
| Triage issues | `updateIssue`, `linkGitHubIssue` |
| Find projects and releases | `listProjects`, `listReleases` |
| Record releases and deploys | `createRelease`, `createDeploy` |

List actions return `items` and `nextCursor`. Pass a nonempty `nextCursor` as
`cursor` with the same filters. `limit` accepts 1 to 100 and defaults to 25.
For `listAlerts`, a project filter can return an empty page with a next cursor.

Omit update fields to keep their values. Pass `assignedTo: ""` to unassign an
issue, or use `user:<id>` or `team:<id>` from its project to assign it.
Set `status` to `resolved`, `unresolved`, or `ignored` to change issue status.
`updateAlert` accepts an empty query, environment, or event type list to clear it.
The optional `project` on an alert update checks membership without changing its projects.
`enrichIssue` returns the issue, available event, description, and warnings.

All 16 calls are synchronous. `sentry.onIssue` remains a subscription. If a
mutation fails without confirmation, check Sentry before calling it again.

**Permissions:** Grant access to the required projects and issues in Sentry.
Use `org:read`, `project:read`, and `event:read` for diagnostic reads.
Grant `event:write` for issue updates and GitHub links. The selected Sentry
GitHub integration must have access to the target repository. Use `team:read`
and project access to validate assignees and notification targets. Grant
organization write access (`org:write`) for metric alert changes.
Use `project:releases` for release and deploy access. If scopes change, update
the personal token or reauthorize the installed Sentry app with the required scopes.

**Rollout:** Deploy public API support before enabling the updated catalog in
automations. Update the canvas and dispatch workers with the same application
version. Use a runner image with renewable-token support and deploy the updated editor assets.
Keep `JWT_SECRET` and `ENCRYPTION_MASTER_KEYS` in the existing server and worker configuration.
For hosted Sentry connections, keep `SUPERPLANE_SENTRY_APP_SLUG`,
`SUPERPLANE_SENTRY_APP_CLIENT_ID`, and `SUPERPLANE_SENTRY_APP_CLIENT_SECRET`
on the API and workers. The optional `SUPERPLANE_SENTRY_APP_API_TOKEN` supports
webhook verification. The runner does not need Sentry credentials.
There are no new deployment keys. Production Launchpad already references the hosted
Sentry app Secret. For staging, configure `sentryApp.secretName` before using hosted connections.

### Linear issue triage

Select a ready Linear connection in the automation's integration settings, or
add `integrations: {linear: {uses: engineering-linear}}` to the automation YAML.
Use the name of a connection in your organization. The published automation pins
the selected connection. The connected Linear account controls resource access.

```javascript
import superplane from "@superplane/sdk";

const filters = { team: "TEAM_ID", query: "release notes", includeCompleted: true };
const page = await superplane.linear.searchIssues(filters);
if (page.pageInfo.hasNextPage) {
  await superplane.linear.searchIssues({ ...filters, after: page.pageInfo.endCursor });
}
await superplane.linear.updateIssue({ team: "TEAM_ID", issue: "ENG-42", assignee: "", priority: "0" });
```

```bash
superplane integrations describe linear.addIssueComment
superplane integrations call linear.addIssueComment --json '{"issue":"ENG-42","body":"Ready for review."}'
```

In an MCP prompt, call `linear_get_issue` with `{"issue":"ENG-42"}`.
Read the issue from `result`. To add a comment, call `linear_add_issue_comment`
with the same input as the Bash example.

| Use | Linear actions |
| --- | --- |
| Read or find issues | `getIssue`, `listIssues`, `searchIssues` |
| Create, update, or retire issues | `createIssue`, `updateIssue`, `archiveIssue`, `deleteIssue` |
| Find resources | `listTeams`, `listProjects`, `listCycles`, `listWorkflowStates`, `listAssignees`, `listLabels` |
| Manage issue labels | `addIssueLabel`, `removeIssueLabel` |
| Read or write comments | `listIssueComments`, `addIssueComment`, `updateIssueComment` |
| Read or manage attachments | `listIssueAttachments`, `createAttachment`, `deleteAttachment` |
| Add a reaction | `addReaction` |

List and search actions return `nodes` and `pageInfo`. Pass `endCursor` as `after`
when `hasNextPage` is true. Keep the same filters between pages. An issue search
or list requires a team or project ID. `includeCompleted` includes completed and
canceled issues. Pages default to 25 items and accept up to 100.

`updateIssue` leaves omitted fields unchanged. Pass `""` for `description`,
`assignee`, or `project` to clear that field. Pass `"0"` to clear priority and `[]`
to replace all labels with an empty list. Use `removeIssueLabel` to remove only
specified labels. Calls reject explicit `null` inputs. Results omit unavailable
issue fields and empty issue label lists. A page with no matches returns `nodes: []`.

`archiveIssue` also archives sub-issues. `deleteIssue` moves the issue and its
accessible, unarchived sub-issues to the trash under Linear's 30-day grace period.
Both calls check Linear's confirmation and can return `entity: null` on success.
If a mutation fails, read the resource before trying again. A label action can
apply some changes before it returns an error. SuperPlane does not retry mutations.

**Rollout:** Deploy the public API with the new catalog first. Then deploy dispatch
and canvas workers and the UI from the same release. Use runner images with
execution-token renewal and keep the Runner API available for renewal. Keep
`JWT_SECRET` and `ENCRYPTION_MASTER_KEYS` on the services that already use them.
Keep `RUNNER_API_BASE_URL` if dispatch workers use it to set a runner-reachable
address. The public API reads the stored Linear token. Existing OAuth callbacks
and integration sync workers still
use `SUPERPLANE_LINEAR_OAUTH_CLIENT_ID` and `SUPERPLANE_LINEAR_OAUTH_CLIENT_SECRET`
for hosted connections. `SUPERPLANE_LINEAR_OAUTH_WEBHOOK_SECRET` is for event
delivery. No new environment variables, secrets, or OAuth scopes are required.
Calls use Linear's existing `read` and `write` scopes and the connected account's
resource permissions. The `admin` scope for webhook management is not required
for agent calls.

### PagerDuty incident response

Select a ready PagerDuty connection in your organization. Publication pins the selected connection to the automation revision.

```yaml
integrations:
  pagerduty: { uses: on-call }
```

```javascript
import superplane from "@superplane/sdk";

const page = await superplane.pagerduty.listIncidents({ limit: 20, services: ["PSVC123"] });
if (page.incidents.length > 0) {
  await superplane.pagerduty.acknowledgeIncident({
    incidentId: page.incidents[0].id,
    fromEmail: "oncall@example.com",
  });
}
```

```bash
superplane integrations describe pagerduty.listIncidents
superplane integrations call pagerduty.listIncidents --json '{"limit":20,"offset":0}'
```

In an MCP prompt, call `pagerduty_list_incidents` with `{"limit":20,"offset":0}`. Read the incidents in `result.incidents`.

Use `superplane integrations describe pagerduty.<action>` for the complete input and result schemas.

| Actions | App OAuth scopes | Result |
| --- | --- | --- |
| `createIncident`, `updateIncident`, `acknowledgeIncident`, `resolveIncident`, `escalateIncident`, `snoozeIncident`, `assignIncident` | `incidents.write` | `incident` |
| `annotateIncident` | `incidents.write`, `incidents.read` | `incident` after adding the note |
| `getIncident`, `listIncidents`, `listNotes`, `listLogEntries` | `incidents.read` | `incident`, `incidents`, `notes`, or `log_entries` |
| `listUsers`, `listServices`, `listTeams` | `users.read`, `services.read`, `teams.read`, respectively | `users`, `services`, or `teams` page |
| `listOnCalls`, `listSchedules`, `getSchedule`, `listEscalationPolicies`, `getEscalationPolicy` | `oncalls.read`, `schedules.read`, or `escalation_policies.read` | `oncalls`, `schedules`, or `escalation_policies` page, or a single `schedule` or `escalation_policy` |
| `requestResponders`, `cancelResponderRequest` | `incidents.write` and coordinated responding | Request reference and observed provider state, or cancellation outcomes by target |
| `getResponderRequest` | `incidents.read` and coordinated responding | Request match and correlated responder state |
| `listMaintenanceWindows`, `getMaintenanceWindow` | `services.read` | `maintenance_windows` page or single `maintenance_window` |
| `createMaintenanceWindow`, `updateMaintenanceWindow`, `deleteMaintenanceWindow` | `services.write` | `maintenance_window` or, after a successful delete, `maintenanceWindowId` |

Pass `nextOffset` as `offset` to fetch the next page when `more` is true. Keep the same filters and `limit`.
Set `total: true` to request the count. PagerDuty returns incident notes without paging.
`listIncidents` defaults to triggered and acknowledged incidents. Pass `statuses: []` to remove that filter.

For incident writes, use `incidentId` or, for creation, `title` and `service`.
Provide `fromEmail` when you use App OAuth or an account API token. A user API token can use its own identity.
Use the same actor input to create a maintenance window. Responder writes use `requesterId` instead.
`acknowledgeIncident` sets `acknowledged`. `resolveIncident` sets `resolved` and can add `resolution` to the resolution log.
`snoozeIncident` takes `duration` in seconds and requires an acknowledged incident.
Omit optional update fields to keep their values. An empty `description` or `assignees` is sent explicitly.
A maintenance window must cover at least one service. Deleting a future window removes it; deleting an active window ends it.
PagerDuty rejects deletion of a window that already ended.

For `requestResponders`, pass `incidentId`, `requesterId`, `message`, and `targets`.
Each target has `id` and `type`: `user_reference` or `escalation_policy_reference`.
`accepted: true` means PagerDuty accepted the request. It does not mean that anyone joined.
Pass the returned `incidentId` and `responderRequestId` to `getResponderRequest`. If no ID is available, use `requestedAt`.
Check `observation` before reading provider states. `unmatched` and `unavailable` do not confirm completion.
`matched` identifies a request, but a responder can still be pending. Check the request's targets and correlated responders.
`cancelResponderRequest` takes an incident, requester, and targets. It cancels pending requests for those targets on that incident.
It can affect more than one request. Check each outcome: `cancelled`, `joined`, `declined`, `not_found`, or `unavailable`.
If a mutation has an uncertain result, check PagerDuty before you repeat it.

**Rollout:** Update the public API and OAuth sync workers first. Deploy dispatch workers, UI, and runner images with regenerated catalog assets.
The existing runner token renewal and server-side connection credentials remain in use. No new deployment variables or secrets are required.
For App OAuth maintenance writes, grant `services.write` in PagerDuty, then enable **Allow maintenance window changes** and save the connection.
Reauthorize the PagerDuty app if it needs a new grant. Connections that do not enable the option keep their current scopes, including `services.read`.

### Add an action to the catalog

For an existing canvas action, implement `core.CallableAction` on the action.
Put provider logic in `Call` and retain the existing canvas output in `Execute`.
For an action that only runners can use, declare it in the integration's
`RunnerActions` method. Supply a result schema and call options in `CallDefinition`.
Configuration fields define the inputs. Use `CallDefinition.InputFields` if a
standalone call needs different fields. Run `make runner.integrations.gen` after changes.

The generator includes integrations with callable actions in the automation schema
and editor. Development setup, CI setup, and release builds regenerate these files
and the runner assets. API and dispatch workers need
the updated application binary. There are no new environment variables or service
credentials. Existing GitHub and Jira permissions still apply.
