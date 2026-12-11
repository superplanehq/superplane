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

- A task run can change its own task, owner, checks, artifacts, and PRs. It can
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
| `tasks.list({ state, limit })`                                                    | Optional state: `draft`, `open`, or `closed`, or a list of states. Limit: 1–100. Returns `{ tasks }`.                                                                                     |
| `tasks.get(input)`                                                                | Pass one selector: `task`, `pull_request` URL, PR `number` with optional `repository`, `commit`, or `origin`. Returns task details and stage information.                                 |
| `tasks.getCurrent()`                                                              | Returns details for the task identified by `SUPERPLANE_TASK_ID`, or `null` when the run has no task.                                                                                       |
| `tasks.create({ title, description, origin })`                                    | Requires title. Description and HTTP(S) origin URL are optional. Returns task identity and `created`. An existing task with the same origin returns `created: false`.                     |
| `tasks.importPullRequest({ pull_request_url, line_id, owner_from_pr })`           | Workspace runs only. Requires a PR URL and line ID. Optional owner assignment uses the GitHub author, then assignees. Imports into Verify; returns task identity and `created`.           |
| `tasks.close({ result })`                                                         | Closes the run's task. Result: `completed` (default), `rejected`, or `failed`. Returns the task.                                                                                          |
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

### AWS resources and operations

Select a ready AWS connection in the automation editor, or add it to the YAML:

```yaml
integrations:
  aws:
    uses: engineering-aws
```

The connection's AWS IAM role and SuperPlane capabilities control what calls can do.
SuperPlane signs AWS requests on the server. The runner receives only the action result.

```javascript
import superplane from "@superplane/sdk";

const instance = await superplane.aws.ec2.getInstance({ region: "us-east-1", instance: "i-0123456789abcdef0" });
console.log(instance.state);

const query = await superplane.aws.cloudwatch.queryLogs({
  region: "us-east-1",
  logGroups: ["/app"],
  queryString: "fields @timestamp, @message | limit 20",
});
const result = await superplane.aws.cloudwatch.getQueryResults({ region: "us-east-1", queryId: query.queryId });
if (result.status === "Complete") console.log(result.rows);
```

```bash
superplane integrations describe aws.ec2.getInstance
superplane integrations call aws.ec2.getInstance --json '{"region":"us-east-1","instance":"i-0123456789abcdef0"}'
```

In an MCP prompt, use `aws_ec2_get_instance` with the same inputs.
Run `superplane integrations list` to see the actions enabled for the selected connection.

| Service | Calls for discovery, status, or cancellation |
| --- | --- |
| CloudWatch | `listAlarms`, `listLogGroups`, `getQueryResults`, `stopQuery` |
| CodeArtifact | `listDomains`, `listRepositories` |
| CodePipeline | `listPipelines`, `listPipelineExecutions`, `getPipelineExecution`, `stopPipelineExecution` |
| EC2 | `listInstances`, `describeInstanceStatus`, `getImage`, `listLoadBalancers`, `describeLoadBalancer` |
| ECR | `listRepositories`, `getImageScanFindings` |
| ECS | `listClusters`, `listServices`, `listTasks`, `describeService`, `describeTask`, `stopTask`, `getCommandSession`, `terminateCommandSession` |
| Lambda | `listFunctions` |
| Managed Prometheus | `listWorkspaces`, `getWorkspace`, `listRuleGroupNamespaces`, `getRuleGroupNamespace` |
| Route 53 | `listHostedZones`, `getChange` |
| SNS | `listTopics`, `listSubscriptions` |
| SQS | `listQueues`, `getQueue` |

An initiation result does not mean the AWS operation finished. Pass its reference
to the applicable status call. Use the same region and connection. Use `stopQuery`
if you no longer need a running Logs Insights query. ECS Exec returns a session
ID. It does not return the stream URL, token, or command output to the runner.
Pass `nextCursor` as `cursor` to fetch the next page from `sqs.listQueues`.
To resize a running EC2 instance from the runner, stop it with `manageInstancePower`.
Confirm it is stopped, call `updateInstance`, then start it if necessary.

**Rollout:** Deploy the API and dispatch workers together, then deploy the editor
with the generated catalog. The existing AWS connection and token renewal apply.
No new environment variables or deployment secrets are required. Grant the IAM
role the permissions for the actions you use. ECS Exec session status and
termination require `ssm:DescribeSessions` and `ssm:TerminateSession`, respectively.

### Google Cloud

Select a ready Google Cloud connection in the automation editor, or add its
name to the automation YAML:

```yaml
integrations:
  gcp:
    uses: sandbox-cloud
```

JavaScript supports flat and service-qualified names. A build launch returns
a build reference. Read the build later to check its status and get the result.

```javascript
import superplane from "@superplane/sdk";

const vm = await superplane.gcp.getVMInstance({ instance: "zones/us-central1-a/instances/sandbox" });
const launch = await superplane.gcp.cloudbuild.runTrigger({ trigger: "sandbox-build" });
const build = await superplane.gcp.cloudbuild.getBuild({ buildId: launch.buildId });
console.log(vm.status, build.status, build.logUrl);
```

```bash
superplane integrations describe gcp.cloudbuild.getBuild
superplane integrations call gcp.cloudbuild.getBuild --json '{"buildId":"sandbox-build-id"}'
```

For MCP, discover the tools with `tools/list` and pass the same inputs:

```json
{"name":"gcp_cloudbuild_get_build","arguments":{"buildId":"sandbox-build-id"}}
```

For regional builds, use the full build resource name. `cancelBuild` requests
cancellation. Read the build again to confirm the final state. Use the provider
operation readers for Compute Engine, Cloud SQL, Cloud DNS, and function
deployments. Check both the status and error fields before using the resource.
Pass `nextPageToken` as `pageToken` to read the next page of a list.

Compute resize, VM creation with firewall rules, image updates, load balancers,
and static IP attachment can require multiple operations. Call
`gcp.compute.getWorkflow` with the returned `workflowId`. If the state is `ready`,
call `gcp.compute.advanceWorkflow`. Repeat until `completed` or `failed`.
If the workflow fails, use `errorCode` and `failedStep` to diagnose the failure.
The first step is `1`. If the state is `unconfirmed`, inspect the provider before
retrying. These workflows are available to the same run and connection until the
run deadline. A failed load balancer workflow can leave resources from earlier
steps. Inspect them before starting another workflow.

The following inventory uses canonical action IDs. Prefix each method with its
namespace. Use `superplane integrations describe` to see inputs and result fields.

| Namespace | Canvas actions available to runners | Runner companions |
| --- | --- | --- |
| `gcp` | `createVM`, `deleteVMInstance`, `getVMInstance`, `manageVMInstancePower`, `updateVMInstanceType`, `getVMInstanceMetrics`, `createImage`, `updateImage`, `deleteImage` | — |
| `gcp.compute` | `createStaticIP`, `deleteStaticIP`, `manageStaticIP`, `createLoadBalancer`, `deleteLoadBalancer`, `createFirewallRule`, `updateFirewallRule`, `deleteFirewallRule` | `listVMInstances`, `listImages`, `getImage`, `listStaticIPs`, `getStaticIP`, `listLoadBalancers`, `getLoadBalancer`, `listFirewallRules`, `getFirewallRule`, `getZoneOperation`, `getRegionOperation`, `getGlobalOperation`, `getWorkflow`, `advanceWorkflow` |
| `gcp.cloudbuild` | `createBuild`, `getBuild`, `runTrigger` | `listBuilds`, `listTriggers`, `getTrigger`, `cancelBuild` |
| `gcp.cloudfunctions` | `invokeFunction` | `listFunctions`, `getFunction`, `deployFunction`, `getOperation` |
| `gcp.artifactregistry` | `getArtifact`, `getArtifactAnalysis` | `listRepositories`, `listPackages`, `listVersions` |
| `gcp.pubsub` | `publishMessage`, `createTopic`, `deleteTopic`, `createSubscription`, `deleteSubscription` | `listTopics`, `getTopic`, `listSubscriptions`, `getSubscription` |
| `gcp.clouddns` | `createRecord`, `deleteRecord`, `updateRecord` | `listManagedZones`, `listRecords`, `getRecord`, `getChange` |
| `gcp.monitoring` | `createAlertingPolicy`, `getAlertingPolicy`, `deleteAlertingPolicy`, `updateAlertingPolicy`, `createSnooze`, `getSnooze`, `expireSnooze` | `listAlertingPolicies`, `listSnoozes` |
| `gcp.cloudsql` | `createDatabase`, `getDatabase`, `deleteDatabase`, `createInstance`, `getInstance`, `deleteInstance` | `listInstances`, `listDatabases`, `getOperation`, `cancelOperation` |
| `gcp.storage` | `createBucket`, `getBucket`, `deleteBucket` | `listBuckets` |
| `gcp.prometheus` | `query`, `queryRange` | — |

**Rollout:** Deploy the public API and dispatch workers together with matching
generated SDK, CLI, and MCP assets. The Runner API continues to issue and renew
execution credentials. Runner images need no Google Cloud CLI or service account
files. No new SuperPlane environment variables or deployment secrets are required.

Enable the APIs for the actions you use. Grant only the Google Cloud IAM
permissions needed by the selected connection. List and status actions require
the relevant resource `list` and `get` permissions. Build cancellation requires
`cloudbuild.builds.update`. Cloud SQL cancellation requires
`cloudsql.instances.update` and applies only to operations Cloud SQL can cancel.
Function deployment requires the Cloud Functions, Cloud Build, Cloud Run, and
Artifact Registry APIs. Grant `cloudfunctions.functions.create`, access to the
Cloud Storage source, and `iam.serviceAccounts.actAs` on the runtime service
account. Deployment status requires `cloudfunctions.operations.get`.
Gen 2 and Cloud Run invocation use an audience-bound identity token. Select a
service account key connection with `run.routes.invoke` for those calls.

### Add an action to the catalog

For an existing canvas action, implement `core.CallableAction` on the action.
Put provider logic in `Call` and retain the existing canvas output in `Execute`.
For an action that only runners can use, declare it in the integration's
`RunnerActions` method. Supply a result schema and call options in `CallDefinition`.
Configuration fields define the inputs. Run `make runner.integrations.gen` after changes.

Use a dotted action name for actions that belong to a service. Start each
segment with a lowercase ASCII letter, followed by ASCII letters or digits.
The catalog rejects reserved JavaScript properties and conflicting paths.
JavaScript uses a nested namespace. Bash and HTTP keep the dotted name.
MCP joins the snake case segments with underscores and rejects duplicate names.

The generator includes integrations with callable actions in the automation schema
and editor. Development setup, CI setup, and release builds regenerate these files
and the runner assets. API and dispatch workers need
the updated application binary. There are no new environment variables or service
credentials. Existing GitHub and Jira permissions still apply.
