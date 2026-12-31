import { describe, expect, it } from "bun:test";
import { dump } from "js-yaml";
import {
  automationDefinitionCanvas,
  automationDefinitionSteps,
  automationDefinitionTriggers,
  automationDefinitionYaml,
  parseAutomationForCanvas,
  newAutomationDefinition,
  type AutomationDefinition,
} from "./customAutomationDefinition";
import type { PlanningReviewStep } from "../pages/planningReviewMockup";
import type { CustomAutomationColumn } from "./customAutomation";

describe("automation YAML validation", () => {
  it.each([true, false])("keeps publish_review_check set to %s after a canvas edit", (enabled) => {
    const source = `apiVersion: v2
kind: Automation
name: Review pull request
publish_review_check: ${enabled}
agent: {enable_reviewer: true}
triggers: [{uses: pull_request_updated}, {uses: manual, run_context: [task]}]
steps: [{name: Review, bash: "echo review"}]
`;
    const definition = parseAutomationForCanvas(source, "verify");
    const edited = automationDefinitionYaml({ ...definition, name: "Review" });
    expect(parseAutomationForCanvas(edited, "verify").publish_review_check).toBe(enabled);
  });

  it("rejects a quoted review check flag", () => {
    const source = automationDefinitionYaml(newAutomationDefinition("verify")) + 'publish_review_check: "true"\n';
    expect(() => parseAutomationForCanvas(source, "verify")).toThrow("Use true or false.");
  });

  it("keeps input declarations and references in serialized automation YAML", () => {
    const source = `apiVersion: v2
kind: Automation
name: Check deployment
inputs:
  destination: {type: string, format: uuid, description: Destination line}
  dry_run: {type: boolean, default: false, enum: [false, true]}
  retries: {type: number, default: 0}
triggers: [{uses: manual}]
steps:
  - name: Check
    prompt: 'Check {{ inputs.destination }}.'
`;
    const definition = parseAutomationForCanvas(source, "verify");
    const edited = parseAutomationForCanvas(automationDefinitionYaml({ ...definition, name: "Review" }), "verify");
    expect(edited.inputs).toEqual({
      destination: { type: "string", format: "uuid", description: "Destination line" },
      dry_run: { type: "boolean", default: false, enum: [false, true] },
      retries: { type: "number", default: 0 },
    });
    expect(edited.steps[0]?.prompt).toBe("Check {{ inputs.destination }}.");
  });

  it.each([{ bash: "pwd" }, { prompt: "Review repo/README.md." }])("rejects a directory on step %j", (body) => {
    const step = { name: "Review", ...body };
    const first = { name: "Start", bash: "pwd" };
    const definition = { ...newAutomationDefinition("backlog"), steps: [first, step] };
    expect(parseAutomationForCanvas(dump(definition), "backlog").steps).toEqual([first, step]);
    const withDirectory = { ...definition, steps: [first, { ...step, working_directory: "repo" }] };
    expect(() => parseAutomationForCanvas(dump(withDirectory), "backlog")).toThrow("steps[1].working_directory");
  });

  it.each([undefined, "0s", "30s", "90m", "2h", "24h"])("preserves an optional timeout of %s", (timeout) => {
    const definition = { ...newAutomationDefinition("backlog"), timeout: timeout };
    expect(parseAutomationForCanvas(automationDefinitionYaml(definition), "backlog").timeout).toBe(timeout);
  });

  it.each(["-1s", "24h1s", "1.5s", "3600", "100000000000000000000h", 3600, null])(
    "rejects an invalid timeout of %s",
    (timeout) => {
      const source =
        automationDefinitionYaml(newAutomationDefinition("backlog")) + `timeout: ${JSON.stringify(timeout)}\n`;
      expect(() => parseAutomationForCanvas(source, "backlog")).toThrow("timeout");
    },
  );

  it.each([
    { model: "workspace-model" },
    { model: "composer", cursor_variant: "effort=high" },
    { harness: "superplane" as const },
    { harness: "codex" as const, credentials: { source: "subscription" as const } },
    { harness: "openrouter" as const, credentials: { source: "hosted" as const } },
  ])("preserves supported agent configuration %j", (agent) => {
    const definition = { ...newAutomationDefinition("backlog"), agent };
    expect(parseAutomationForCanvas(automationDefinitionYaml(definition), "backlog").agent).toEqual(agent);
  });

  it.each([
    [{ cursor_variant: "effort=high" }, "agent.model"],
    [{ harness: "codex", model: "gpt", cursor_variant: "effort=high" }, "agent.cursor_variant"],
    [{ harness: "cursor", thinking_level: "high" }, "agent.thinking_level"],
    [{ model: "composer", cursor_variant: "effort=high", thinking_level: "high" }, "agent.thinking_level"],
  ] as const)("rejects incompatible Grok Build fields in %j", (agent, path) => {
    const source = dump({ ...newAutomationDefinition("backlog"), agent });
    expect(() => parseAutomationForCanvas(source, "backlog")).toThrow(path);
  });

  it.each([
    ["harness: superplane\n  credentials: {source: hosted}", "agent.credentials"],
    ["harness: openrouter\n  credentials: {source: subscription}", "agent.credentials.source"],
    ["harness: codex\n  credentials: {source: subscription, name: team}", "agent.credentials.name"],
    ["harness: openrouter\n  credentials: {source: hosted, name: team}", "agent.credentials.name"],
    ["harness: claude-code\n  credentials: {source: integration, name: team}", "workspace settings"],
    ["harness: codex\n  credentials: {source: unknown}", "agent.credentials.source"],
  ])("rejects unsupported credentials %s", (agent, path) => {
    const source = automationDefinitionYaml(newAutomationDefinition("backlog")) + `agent:\n  ${agent}\n`;
    expect(() => parseAutomationForCanvas(source, "backlog")).toThrow(path);
  });
});

describe("automation Canvas agent configuration", () => {
  it("uses the workspace agent when YAML omits the agent", () => {
    const visual = automationDefinitionCanvas(newAutomationDefinition("backlog"), {
      component: "runnerCodex",
      credentialSource: "subscription",
    });
    expect(visual.draft.components[0]?.component).toBe("runnerCodex");
  });

  it.each([
    { harness: "codex", credentials: { source: "subscription" } },
    {
      harness: "cursor",
      credentials: { source: "subscription" },
      model: "composer::native",
      cursor_variant: "effort-high",
    },
    { harness: "claude-code", credentials: { source: "subscription" } },
    { harness: "openrouter", credentials: { source: "hosted" } },
  ] as const)("preserves credentials for $harness", (agent) => {
    const definition = { ...newAutomationDefinition("backlog"), agent };
    expect(parseAutomationForCanvas(automationDefinitionYaml(definition), "backlog").agent).toEqual(agent);
  });

  it.each([
    { harness: "superplane", credentials: { source: "integration", name: "team" } },
    { harness: "cursor", credentials: { source: "hosted" } },
    { harness: "openrouter", credentials: { source: "subscription" } },
    { harness: "codex", credentials: { source: "subscription", name: "team" } },
    { harness: "openrouter", credentials: { source: "hosted", name: "team" } },
    { harness: "codex", credentials: { source: "unknown" } },
  ])("rejects invalid credentials: %j", (agent) => {
    const yaml = automationDefinitionYaml(newAutomationDefinition("backlog"));
    expect(() => parseAutomationForCanvas(`${yaml}\nagent: ${JSON.stringify(agent)}`, "backlog")).toThrow(
      "agent.credentials",
    );
  });
});

describe("canonical execution options", () => {
  it("keeps nested false values and explicit choices while projecting durations", () => {
    const agent = {
      additional_instructions: "",
      thinking_level: "high",
      timeout: "120m",
      skip_setup_commands: false,
      skip_repository_checkout: false,
    };
    const definition = parseAutomationForCanvas(
      automationDefinitionYaml({ ...newAutomationDefinition("backlog"), agent }),
      "backlog",
    );
    expect(definition.agent).toEqual(agent);
    expect(automationDefinitionCanvas(definition).draft.components[0]?.configuration.executionTimeoutSeconds).toBe(
      7200,
    );
  });

  it("rejects conflicting timeout scopes at the agent field", () => {
    const definition = { ...newAutomationDefinition("backlog"), timeout: "2h", agent: { timeout: "90m" } };
    expect(() => parseAutomationForCanvas(automationDefinitionYaml(definition), "backlog")).toThrow("agent.timeout");
  });

  it.each([
    ["timeout_seconds: 3600", "timeout"],
    ["runs_on_task: false", "run_context"],
    ["skip_setup_commands: false", "agent.skip_setup_commands"],
    ["skip_repository_checkout: false", "agent.skip_repository_checkout"],
    ["triggers: [{use: manual}]", "uses"],
    ['triggers: [{uses: schedule, config: {cron: "0 9 * * *", utc_offset: 1}}]', "timezone"],
  ])("rejects replaced syntax %s", (field, replacement) => {
    const original = automationDefinitionYaml(newAutomationDefinition("backlog"));
    const source = field.startsWith("triggers:")
      ? original.replace(/triggers:[\s\S]*?steps:/, field + "\nsteps:")
      : original + field + "\n";
    expect(() => parseAutomationForCanvas(source, "backlog")).toThrow(replacement);
  });

  it("keeps schedule and manual contexts independent", () => {
    const definition: AutomationDefinition = {
      ...newAutomationDefinition("verify"),
      triggers: [{ uses: "schedule", config: { cron: "0 9 * * *", timezone: "-3.5" } }, { uses: "manual" }],
    };
    const parsed = parseAutomationForCanvas(automationDefinitionYaml(definition), "verify");
    const visual = automationDefinitionCanvas(parsed);
    expect(visual.triggers[0]?.runContext).toBeUndefined();
    expect(automationDefinitionTriggers(visual.triggers, "verify")).toEqual(definition.triggers);
  });
});

// A form save must not turn a leave trigger into an enter trigger.
describe("leave trigger conversion", () => {
  it.each(["backlog", "implement", "verify", "done"] as const)("preserves leave triggers in %s", (stage) => {
    const definition = newAutomationDefinition(stage);
    definition.triggers = [{ id: "leave", uses: "task_leaves_stage" }];
    const parsed = parseAutomationForCanvas(automationDefinitionYaml(definition), stage);
    const visual = automationDefinitionCanvas(parsed);
    expect(visual.triggers[0]?.mode).toBe("leave");
    expect(automationDefinitionTriggers(visual.triggers, stage)).toEqual(definition.triggers);
    expect(() =>
      parseAutomationForCanvas(
        automationDefinitionYaml({
          ...definition,
          triggers: [{ uses: "task_leaves_stage", run_context: ["workspace"] }],
        }),
        stage,
      ),
    ).toThrow();
  });
});

describe("webhook trigger conversion", () => {
  const webhookDefinition = (): AutomationDefinition => ({
    ...newAutomationDefinition("backlog"),
    triggers: [{ id: "intake", uses: "webhook", config: { webhook_id: "webhook-1" } }],
  });

  it("preserves a Backlog webhook trigger and runs it with no task", () => {
    const definition = webhookDefinition();
    const visual = automationDefinitionCanvas(
      parseAutomationForCanvas(automationDefinitionYaml(definition), "backlog"),
    );

    expect(visual.triggers[0]?.runContext).toBeUndefined();
    expect(visual.triggers[0]).toEqual(expect.objectContaining({ mode: "webhook", webhookId: "webhook-1" }));
    expect(automationDefinitionTriggers(visual.triggers, "backlog")).toEqual(definition.triggers);
  });

  it.each<CustomAutomationColumn>(["implement", "verify", "done"])("accepts a webhook trigger in %s", (stage) => {
    const visual = automationDefinitionCanvas(
      parseAutomationForCanvas(automationDefinitionYaml(webhookDefinition()), stage),
    );
    expect(visual.triggers[0]?.runContext).toBeUndefined();
    expect(visual.triggers[0]?.mode).toBe("webhook");
  });

  it.each(["task_enters_stage", "manual"] as const)("keeps %s next to a webhook on a custom stage", (uses) => {
    const stage: CustomAutomationColumn = "custom-qa";
    const definition = webhookDefinition();
    definition.triggers.unshift({ id: "task-trigger", uses });
    const visual = automationDefinitionCanvas(parseAutomationForCanvas(automationDefinitionYaml(definition), stage));
    expect(visual.triggers[0]?.runContext).toBeUndefined();
    expect(automationDefinitionTriggers(visual.triggers, stage)).toEqual(definition.triggers);
  });

  it("accepts a custom stage automation that only a webhook starts", () => {
    const stage: CustomAutomationColumn = "custom-qa";
    const definition = webhookDefinition();
    const visual = automationDefinitionCanvas(parseAutomationForCanvas(automationDefinitionYaml(definition), stage));
    expect(automationDefinitionTriggers(visual.triggers, stage)).toEqual(definition.triggers);
  });

  const duplicate = webhookDefinition();
  duplicate.triggers.push({ id: "again", uses: "webhook", config: { webhook_id: "webhook-1" } });
  it.each<[CustomAutomationColumn, AutomationDefinition, string]>([
    [
      "backlog",
      {
        ...webhookDefinition(),
        triggers: [{ uses: "webhook", config: { webhook_id: "webhook-1" }, run_context: ["task"] }],
      },
      "run_context",
    ],
    ["backlog", duplicate, "triggers[1].config.webhook_id"],
  ])("rejects an invalid webhook trigger in %s", (stage, definition, path) => {
    expect(() => parseAutomationForCanvas(automationDefinitionYaml(definition), stage)).toThrow(path);
  });
});

describe("per-trigger run contexts", () => {
  it.each([
    undefined,
    { only_org_members: false },
    { include_drafts: false, only_org_members: true },
    { include_drafts: true },
  ])("preserves PR-opened configuration %j alongside PR updates", (config) => {
    const source = dump({
      ...newAutomationDefinition("verify"),
      triggers: [
        {
          id: "opened",
          uses: "pull_request_opened",
          config,
        },
        { id: "updated", uses: "pull_request_updated" },
      ],
    });
    const parsed = parseAutomationForCanvas(source, "verify");
    const visual = automationDefinitionCanvas(parsed);
    expect(automationDefinitionTriggers(visual.triggers, "verify")).toEqual(parsed.triggers);
    for (const stage of ["backlog", "implement", "done", "custom-qa"] as const) {
      const outsideVerify = parseAutomationForCanvas(source, stage);
      expect(automationDefinitionTriggers(automationDefinitionCanvas(outsideVerify).triggers, stage)).toEqual(
        parsed.triggers,
      );
    }
  });
  it.each([
    ["backlog", "manual", undefined],
    ["verify", "manual", ["workspace"]],
    ["backlog", "manual", ["workspace", "task"]],
    ["implement", "manual", ["workspace"]],
    ["custom-qa", "manual", ["task", "workspace"]],
    ["backlog", "task_enters_stage", ["task"]],
    ["verify", "pull_request_updated", ["task"]],
    ["backlog", "task_leaves_stage", ["task"]],
    ["backlog", "schedule", ["workspace"]],
    ["custom-qa", "webhook", ["workspace"]],
  ] as const)("preserves authored %s/%s contexts %j", (stage, uses, contexts) => {
    const trigger = {
      uses,
      ...(contexts ? { run_context: [...contexts] } : {}),
      ...(uses === "schedule"
        ? { config: { cron: "0 9 * * *" } }
        : uses === "webhook"
          ? { config: { webhook_id: "hook" } }
          : {}),
    };
    const source = dump({
      ...newAutomationDefinition(stage),
      triggers: [trigger],
    });
    const parsed = parseAutomationForCanvas(source, stage);
    const visual = automationDefinitionCanvas(parsed);
    expect(
      automationDefinitionTriggers(
        visual.triggers,
        stage,
        new Map(visual.triggers.map((trigger, index) => [trigger.id, parsed.triggers[index]!])),
      ),
    ).toEqual(parsed.triggers);
  });

  it.each([
    ["backlog", "manual", []],
    ["backlog", "manual", ["task", "task"]],
    ["backlog", "manual", ["both"]],
    ["backlog", "manual", "task"],
    ["done", "manual", ["workspace"]],
    ["verify", "pull_request_updated", ["workspace"]],
    ["verify", "pull_request_opened", ["task"]],
    ["backlog", "schedule", ["task"]],
    ["backlog", "webhook", ["task"]],
    ["done", "task_leaves_stage", ["workspace"]],
  ] as const)("rejects unsupported %s/%s contexts %j at the trigger field", (stage, uses, contexts) => {
    const trigger = {
      uses,
      run_context: contexts,
      ...(uses === "schedule"
        ? { config: { cron: "0 9 * * *" } }
        : uses === "webhook"
          ? { config: { webhook_id: "hook" } }
          : {}),
    };
    const source = dump({
      ...newAutomationDefinition(stage),
      triggers: [trigger],
    });
    expect(() => parseAutomationForCanvas(source, stage)).toThrow("triggers[0].run_context");
  });

  it.each(["task_enters_stage", "task_leaves_stage", "pull_request_updated"] as const)(
    "accepts schedule with %s",
    (uses) => {
      const stage = uses === "pull_request_updated" ? "verify" : "backlog";
      const definition: AutomationDefinition = {
        ...newAutomationDefinition(stage),
        triggers: [
          { id: "clock", uses: "schedule", config: { cron: "0 9 * * *" } },
          { id: "task", uses },
        ],
      };
      const parsed = parseAutomationForCanvas(automationDefinitionYaml(definition), stage);
      const visual = automationDefinitionCanvas(parsed);
      expect(
        automationDefinitionTriggers(
          visual.triggers,
          stage,
          new Map(visual.triggers.map((trigger, index) => [trigger.id, parsed.triggers[index]!])),
        ),
      ).toEqual(parsed.triggers);
    },
  );

  it("rejects automation-wide context and unsupported custom-stage triggers", () => {
    expect(() =>
      parseAutomationForCanvas(
        automationDefinitionYaml(newAutomationDefinition("backlog")) + "run_context: task\n",
        "backlog",
      ),
    ).toThrow("Automation.run_context");
    for (const trigger of [{ uses: "schedule", config: { cron: "0 9 * * *" } }, { uses: "task_leaves_stage" }]) {
      expect(() =>
        parseAutomationForCanvas(
          dump({
            ...newAutomationDefinition("custom-qa"),
            triggers: [trigger],
          }),
          "custom-qa",
        ),
      ).toThrow("triggers[0].uses");
    }
  });
});

describe("JavaScript steps", () => {
  it("round trips scripts, secrets, and PR grants through the visual draft", () => {
    const script =
      'import superplane from "@superplane/sdk";\nawait superplane.pullRequests.addComment({body: `Review ${process.env.PR_NUMBER}`});\n';
    const source = dump({
      ...newAutomationDefinition("verify"),
      github_pull_request_tools: ["add_pull_request_comment"],
      steps: [{ name: "Comment", javascript: script, secrets: ["TOKEN"] }],
    });
    const definition = parseAutomationForCanvas(source, "verify");
    const visual = automationDefinitionCanvas(definition);
    const steps = visual.draft.components[0]!.configuration.steps as PlanningReviewStep[];
    expect(steps[0]).toEqual(expect.objectContaining({ type: "javascript", command: script, secrets: ["TOKEN"] }));
    const saved = { ...definition, steps: automationDefinitionSteps(steps) };
    expect(parseAutomationForCanvas(automationDefinitionYaml(saved), "verify")).toEqual(definition);
  });

  it.each([
    { javascript: "" },
    { javascript: "console.log(1)", bash: "pwd" },
    { javascript: "console.log(1)", prompt: "Review" },
    { javascript: "console.log(1)", working_directory: "repo" },
  ])("rejects invalid JavaScript steps %j", (step) => {
    const source = dump({ ...newAutomationDefinition("verify"), steps: [{ name: "Run", ...step }] });
    expect(() => parseAutomationForCanvas(source, "verify")).toThrow("steps[0]");
  });
});

it.each([
  { tools: ["unknown"] },
  { tools: ["merge_pull_request", "merge_pull_request"] },
  { tools: "merge_pull_request" },
])("rejects invalid PR grants $tools", ({ tools }) => {
  const source = dump({ ...newAutomationDefinition("verify"), github_pull_request_tools: tools });
  expect(() => parseAutomationForCanvas(source, "verify")).toThrow("github_pull_request_tools");
});

it("keeps named integration bindings through visual edits and YAML serialization", () => {
  const source = `apiVersion: v2
kind: Automation
name: Read issues
integrations:
  github: {uses: engineering-github}
  jira: {uses: engineering-jira}
  slack: {uses: engineering-slack}
  pagerduty: {uses: on-call}
  gitlab: {uses: engineering-gitlab}
  sentry: {uses: engineering-sentry}
triggers: [{uses: manual}]
steps: [{name: Read, javascript: 'console.log("ready")'}]
`;
  const parsed = parseAutomationForCanvas(source, "verify");
  const edited = { ...parsed, name: "Updated name" };
  expect(parseAutomationForCanvas(automationDefinitionYaml(edited), "verify").integrations).toEqual({
    github: { uses: "engineering-github" },
    jira: { uses: "engineering-jira" },
    slack: { uses: "engineering-slack" },
    pagerduty: { uses: "on-call" },
    gitlab: { uses: "engineering-gitlab" },
    sentry: { uses: "engineering-sentry" },
  });
  expect(() =>
    parseAutomationForCanvas(source.replace("github: {uses: engineering-github}", "github: {id: wrong}"), "verify"),
  ).toThrow();
  expect(() =>
    parseAutomationForCanvas(
      source.replace("slack: {uses: engineering-slack}", "unknown: {uses: engineering-slack}"),
      "verify",
    ),
  ).toThrow();
});
