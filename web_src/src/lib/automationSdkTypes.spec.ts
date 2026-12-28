import { expect, test } from "bun:test";
import path from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";

test("SDK types enforce conditional action inputs and keep default strategies optional", () => {
  const directory = fileURLToPath(new URL("../../../pkg/components/runner/superplane_mcp/", import.meta.url));
  const consumer = path.join(directory, "consumer.ts");
  const source = `import superplane from "@superplane/sdk";
await superplane.tasks.close();
await superplane.tasks.close({ result: "completed" });
await superplane.tasks.close({ task: "SP-42" });
const archivedTask = await superplane.tasks.close({ task: "SP-42", result: "archived" });
if (archivedTask.result === "archived") archivedTask.key;
// @ts-expect-error Archive requires a task reference.
await superplane.tasks.close({ result: "archived" });
// @ts-expect-error An explicit task can only be archived.
await superplane.tasks.close({ task: "SP-42", result: "completed" });
await superplane.github.createReview({ repository: "acme/api", pullNumber: "42", event: "APPROVE" });
await superplane.github.createReview({ repository: "acme/api", pullNumber: "42", event: "COMMENT", body: "Ready" });
// @ts-expect-error A conversation review requires a body.
await superplane.github.createReview({ repository: "acme/api", pullNumber: "42", event: "COMMENT" });
// @ts-expect-error A change request requires a body.
await superplane.github.createReview({ repository: "acme/api", pullNumber: "42", event: "REQUEST_CHANGES" });
await superplane.github.createRelease({ repository: "acme/api", tagName: "v1" });
await superplane.github.createRelease({ repository: "acme/api", versionStrategy: "patch" });
// @ts-expect-error The default manual strategy requires a tag.
await superplane.github.createRelease({ repository: "acme/api" });
await superplane.github.getRelease({ repository: "acme/api", releaseStrategy: "latest" });
await superplane.github.getRelease({ repository: "acme/api", releaseStrategy: "byId", releaseId: "1" });
// @ts-expect-error Lookup by ID requires an ID.
await superplane.github.getRelease({ repository: "acme/api", releaseStrategy: "byId" });
// @ts-expect-error The default specific strategy requires a tag.
await superplane.github.updateRelease({ repository: "acme/api", draft: false });
await superplane.github.updateRelease({ repository: "acme/api", tagName: "v1", draft: false });
await superplane.jira.getWorkflow({ project: "ENG", issueKey: "ENG-1" });
// @ts-expect-error Workflow discovery requires its project context.
await superplane.jira.getWorkflow({ issueKey: "ENG-1" });
const notification = await superplane.slack.sendTextMessage({ channel: "C123", text: "Ready" });
await superplane.slack.sendThreadReply({ channel: notification.channel, threadTs: notification.ts, text: "Done" });
const handoff = await superplane.slack.waitForButtonClick({ channel: notification.channel, message: "Approve?" });
const status = await superplane.slack.getInteraction({ operationId: handoff.operationId });
const selection: string | undefined = status.value;
// @ts-expect-error Slack timestamps must be strings.
await superplane.slack.deleteMessage({ channel: "C123", ts: 17.01 });
const incidentPage = await superplane.pagerduty.listIncidents({ offset: 0, total: false, services: ["PSVC"] });
const nextOffset: number | undefined = incidentPage.nextOffset;
await superplane.pagerduty.acknowledgeIncident({ incidentId: incidentPage.incidents[0].id });
// @ts-expect-error Incident IDs are strings.
await superplane.pagerduty.acknowledgeIncident({ incidentId: 42 });
await superplane.pagerduty.getResponderRequest({ incidentId: "P123", responderRequestId: "PREQ" });
await superplane.pagerduty.getResponderRequest({ incidentId: "P123", requestedAt: "2026-12-11T18:17:00Z" });
// @ts-expect-error A responder lookup requires a selector.
await superplane.pagerduty.getResponderRequest({ incidentId: "P123" });
const conflictingSelectors = { incidentId: "P123", responderRequestId: "PREQ", requestedAt: "2026-12-11T18:17:00Z" };
// @ts-expect-error A responder lookup cannot use both selectors, even from a variable.
await superplane.pagerduty.getResponderRequest(conflictingSelectors);
const pipeline = await superplane.gitlab.runPipeline({ project: "42", ref: "refs/heads/main" });
const pipelineState: string = (await superplane.gitlab.getPipeline({ project: pipeline.project, pipeline: pipeline.pipeline })).status;
const issues = await superplane.gitlab.listIssues({ project: "42", search: "regression" });
const issueId: number = issues.items[0].iid;
await superplane.gitlab.updateIssue({ project: "42", issueIid: String(issueId), assignees: [] });
// @ts-expect-error GitLab multi-resource fields expect an array of IDs.
await superplane.gitlab.updateIssue({ project: "42", issueIid: "7", assignees: "9" });
// @ts-expect-error GitLab diffs require the merge request IID.
await superplane.gitlab.getMergeRequestDiffs({ project: "42" });
const page = await superplane.linear.listIssues({ team: "t1", includeCompleted: false });
const issue = await superplane.linear.updateIssue({ team: "t1", issue: page.nodes[0].id, labels: [], assignee: "" });
const assignee: string | undefined = issue.assignee?.id;
const next = await superplane.linear.listIssues({ team: "t1", after: page.pageInfo.endCursor });
const archived = await superplane.linear.archiveIssue({ team: "t1", issue: next.nodes[0].id });
const archivedIssue: string | undefined = archived.entity?.identifier;
// @ts-expect-error A label replacement is an array of IDs.
await superplane.linear.updateIssue({ team: "t1", issue: "ENG-42", labels: "l1" });
`;
  const options: ts.CompilerOptions = {
    noEmit: true,
    strict: true,
    skipLibCheck: true,
    target: ts.ScriptTarget.ESNext,
    module: ts.ModuleKind.ESNext,
  };
  const host = ts.createCompilerHost(options);
  const getSourceFile = host.getSourceFile.bind(host);
  host.getSourceFile = (fileName, languageVersion, onError, shouldCreateNewSourceFile) =>
    fileName === consumer
      ? ts.createSourceFile(fileName, source, ts.ScriptTarget.ESNext, true)
      : getSourceFile(fileName, languageVersion, onError, shouldCreateNewSourceFile);
  const program = ts.createProgram(
    [consumer, path.join(directory, "sdk.d.ts"), path.join(directory, "generated/integrations.d.ts")],
    options,
    host,
  );
  expect(
    ts
      .getPreEmitDiagnostics(program)
      .map((diagnostic) => ts.flattenDiagnosticMessageText(diagnostic.messageText, "\n")),
  ).toEqual([]);
});
