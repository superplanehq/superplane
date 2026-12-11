import { expect, test } from "bun:test";
import { execFile } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import ts from "typescript";

const root = fileURLToPath(new URL("../../../", import.meta.url));
const directory = path.join(root, "pkg/components/runner/superplane_mcp");
const consumer = path.join(directory, "consumer.ts");

test("SDK types enforce conditional action inputs and keep default strategies optional", () => {
  const source = `import superplane from "@superplane/sdk";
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
`;
  const service = sdkLanguageService(source);
  try {
    expect(diagnostics(service)).toEqual([]);
  } finally {
    service.dispose();
  }
});

test("generated service namespaces support typed calls and completion", async () => {
  const assets = await mkdtemp(path.join(tmpdir(), "runner-integrations-"));
  try {
    await promisify(execFile)("go", ["run", "./cmd/runner-integrations/testdata/qualified.go", assets], {
      cwd: root,
      timeout: 45_000,
    });
    const source = `import superplane from "@superplane/sdk";
const instance = await superplane.sample.compute.instances.getInstance({ id: "instance-1" });
const running: boolean = instance.running;
// @ts-expect-error The result field is not a string.
const text: string = instance.running;
// @ts-expect-error Instance IDs are strings.
await superplane.sample.compute.instances.getInstance({ id: 1 });
// @ts-expect-error An input is required.
await superplane.sample.compute.instances.getInstance();
// @ts-expect-error No other instance method was generated.
await superplane.sample.compute.instances.deleteInstance({ id: "instance-1" });
`;
    const service = sdkLanguageService(source, [path.join(assets, "integrations.d.ts")]);
    try {
      expect(diagnostics(service)).toEqual([]);
      for (const [prefix, name] of [
        ["superplane.sample.", "compute"],
        ["superplane.sample.compute.", "instances"],
        ["superplane.sample.compute.instances.", "getInstance"],
      ]) {
        const position = source.indexOf(prefix) + prefix.length;
        expect(service.getCompletionsAtPosition(consumer, position, {})?.entries.map((entry) => entry.name)).toContain(
          name,
        );
      }
    } finally {
      service.dispose();
    }
  } finally {
    await rm(assets, { recursive: true, force: true });
  }
}, 55_000);

function sdkLanguageService(source: string, extraFiles: string[] = []) {
  const options: ts.CompilerOptions = {
    noEmit: true,
    strict: true,
    skipLibCheck: true,
    target: ts.ScriptTarget.ESNext,
    module: ts.ModuleKind.ESNext,
  };
  return ts.createLanguageService({
    ...ts.sys,
    useCaseSensitiveFileNames: () => ts.sys.useCaseSensitiveFileNames,
    getCompilationSettings: () => options,
    getScriptFileNames: () => [
      consumer,
      path.join(directory, "sdk.d.ts"),
      path.join(directory, "generated/integrations.d.ts"),
      ...extraFiles,
    ],
    getScriptVersion: () => "0",
    getScriptSnapshot(fileName) {
      const text = fileName === consumer ? source : ts.sys.readFile(fileName);
      return text === undefined ? undefined : ts.ScriptSnapshot.fromString(text);
    },
    getDefaultLibFileName: ts.getDefaultLibFilePath,
  });
}

function diagnostics(service: ts.LanguageService) {
  const program = service.getProgram();
  if (!program) throw new Error("The SDK consumer did not compile.");
  return ts
    .getPreEmitDiagnostics(program)
    .map((diagnostic) => ts.flattenDiagnosticMessageText(diagnostic.messageText, "\n"));
}
