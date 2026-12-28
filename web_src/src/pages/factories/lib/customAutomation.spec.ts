import { describe, expect, it } from "bun:test";

import { buildColumnAutomations, columnAutomationOpenPath } from "./columnAutomations";
import {
  customAutomationDraft,
  customAutomationAllowsManualStart,
  customAutomationTriggerContexts,
  newCustomAutomationTrigger,
  customAutomationModeCopy,
  customAutomationSettings,
  customAutomationSettingsForTriggers,
  customAutomationSchedule,
  customAutomationTriggers,
  customAutomationMode,
  workspaceAgentFromOnboarding,
} from "./customAutomation";
import { customAutomationIdFromSearch } from "./customAutomationPaths";

describe("custom automation settings", () => {
  it.each([
    { repositories: undefined, allRepositories: true },
    { repositories: [], allRepositories: false },
    { repositories: ["acme/app"], allRepositories: false },
  ])("sends explicit PR repository selection: %j", ({ repositories, allRepositories }) => {
    const trigger = { ...newCustomAutomationTrigger("pr_opened"), repositories };
    const settings = customAutomationSettingsForTriggers([trigger], customAutomationDraft());
    expect(settings.triggers?.[0]).toMatchObject({ allRepositories });
    expect(settings.triggers?.[0]?.repositories).toEqual(repositories);
    const savedTrigger = { ...settings.triggers?.[0], repositories: repositories?.length ? repositories : undefined };
    expect(customAutomationTriggers({ settings: { triggers: [savedTrigger] } })[0].repositories).toEqual(repositories);
  });

  it.each([
    { modes: ["START_MODE_MANUAL"], runsOnTask: true, eligible: true },
    { modes: ["START_MODE_AUTOMATIC", "START_MODE_MANUAL"], runsOnTask: true, eligible: true },
    { modes: ["START_MODE_AUTOMATIC"], runsOnTask: true, eligible: false },
    { modes: ["START_MODE_MANUAL"], runsOnTask: false, eligible: false },
  ] as const)("admits task actions from trigger settings: %j", ({ modes, runsOnTask, eligible }) => {
    expect(customAutomationAllowsManualStart({ runsOnTask, triggers: modes.map((startMode) => ({ startMode })) })).toBe(
      eligible,
    );
  });
  it("preserves a saved schedule offset and ordered steps across trigger changes", () => {
    const automation = {
      settings: {
        startMode: "START_MODE_SCHEDULED" as const,
        schedule: { cronExpression: "30 0 9 * * MON-FRI", utcOffset: 5.75 },
        steps: [
          { name: "Test", type: "TYPE_BASH" as const, command: "make test", secrets: ["deploy"] },
          { name: "Review", type: "TYPE_PROMPT" as const, prompt: "Review the repository." },
        ],
      },
    };
    const draft = customAutomationDraft(automation);
    const schedule = customAutomationSchedule(automation);
    expect(schedule).toEqual(automation.settings.schedule);
    expect(customAutomationMode(automation.settings.startMode)).toBe("scheduled");
    const saved = customAutomationSettings("scheduled", draft, "clock", schedule);
    expect(saved.schedule).toEqual(automation.settings.schedule);
    expect(saved.startMode).toBe("START_MODE_SCHEDULED");
    expect(customAutomationSettings("manual", draft).steps).toEqual(saved.steps);
    expect(customAutomationSettings("automatic", draft).steps).toEqual(saved.steps);
    expect(customAutomationSettings("leave", draft).startMode).toBe("START_MODE_ON_LEAVE");
    expect(customAutomationMode("START_MODE_ON_LEAVE")).toBe("leave");
    expect(customAutomationModeCopy("leave", "verify").trigger).toBe("When a task leaves Verify");
    expect(
      customAutomationSchedule({
        settings: { startMode: "START_MODE_SCHEDULED", schedule: { cronExpression: "0 9 * * *" } },
      }).utcOffset,
    ).toBe(0);
  });
  it("maps saved agent and ordered steps into the shared editor and back", () => {
    const draft = customAutomationDraft({
      automation: { id: "review-1", name: "Security review" },
      provider: "bitbucket",
      settings: {
        startMode: "START_MODE_AUTOMATIC",
        fleetId: "team-builds",
        agent: {
          component: "runnerClaudeCode",
          model: "claude-sonnet",
          credentialSource: "integration",
          credentialIntegrationName: "claude-team",
        },
        steps: [
          { name: "Review", type: "TYPE_PROMPT", prompt: "Review this change." },
          { name: "Test", type: "TYPE_BASH", command: "make test" },
        ],
      },
    });

    expect(draft.components[0]?.configuration.steps).toEqual([
      { name: "Review", type: "prompt", prompt: "Review this change.", command: undefined },
      { name: "Test", type: "bash", prompt: undefined, command: "make test" },
    ]);
    expect(customAutomationSettings("automatic", draft)).toEqual({
      startMode: "START_MODE_AUTOMATIC",
      maxSimultaneousRuns: 1,
      icon: "sparkles",
      fleetId: "team-builds",
      executionTimeoutSeconds: 3600,
      skipSetupCommands: false,
      skipRepositoryCheckout: false,
      agent: {
        component: "runnerClaudeCode",
        model: "claude-sonnet",
        credentialSource: "integration",
        credentialIntegrationName: "claude-team",
      },
      steps: [
        {
          name: "Review",
          type: "TYPE_PROMPT",
          prompt: "Review this change.",
          command: undefined,
          secrets: undefined,
        },
        {
          name: "Test",
          type: "TYPE_BASH",
          prompt: undefined,
          command: "make test",
          secrets: undefined,
        },
      ],
    });
  });

  it.each([undefined, {}])("saves the draft agent and run duration without settings (%j)", (automation) => {
    const draft = customAutomationDraft(automation);
    draft.components[0]!.component = "runnerClaudeCode";
    draft.components[0]!.configuration.model = "claude-opus";
    draft.components[0]!.configuration.executionTimeoutSeconds = 7200;

    const settings = customAutomationSettings("manual", draft);

    expect(settings.agent).toEqual({ component: "runnerClaudeCode", model: "claude-opus" });
    expect(settings.executionTimeoutSeconds).toBe(7200);
    expect(settings.steps).toEqual([{ name: "Hello world", type: "TYPE_BASH", command: 'echo "hello world"' }]);
  });

  it.each([{ settings: {} }, { settings: { steps: [] } }])(
    "keeps draft steps empty for existing settings (%j)",
    (automation) => {
      expect(customAutomationDraft(automation).components[0]?.configuration.steps).toEqual([]);
    },
  );

  it("omits the agent when the draft has no components", () => {
    expect(customAutomationSettings("manual", { title: "Custom automation", components: [] }).agent).toBeUndefined();
  });

  it("omits the agent when the draft component has no identifier", () => {
    expect(customAutomationSettings("manual", customAutomationDraft()).agent).toBeUndefined();
  });

  it("uses an empty model and omits credentials for an invalid model and empty source", () => {
    const draft = customAutomationDraft({ settings: { agent: { component: "runnerClaudeCode" } } });
    draft.components[0]!.configuration.model = 42;
    draft.components[0]!.configuration.credentials = { source: "", integration: { name: "claude-team" } };

    expect(customAutomationSettings("manual", draft).agent).toStrictEqual({ component: "runnerClaudeCode", model: "" });
  });

  it("does not send integration credentials for the SuperPlane agent", () => {
    const draft = customAutomationDraft({ settings: { agent: { component: "runnerSuperPlane" } } });
    draft.components[0]!.configuration.credentials = { source: "integration", integration: { name: "team" } };

    expect(customAutomationSettings("automatic", draft).agent).toStrictEqual({
      component: "runnerSuperPlane",
      model: "",
    });
  });

  it("fills an empty create draft from the workspace agent", () => {
    const draft = customAutomationDraft({
      settings: {
        agent: workspaceAgentFromOnboarding(
          { agentHarness: "AGENT_HARNESS_CLAUDE_CODE", agentIntegrationId: "claude" },
          [{ metadata: { id: "claude", name: "team", integrationName: "claude" }, status: { state: "ready" } }],
        ),
      },
    });

    expect(draft.components[0]?.component).toBe("runnerClaudeCode");
    expect(customAutomationSettings("manual", draft).agent?.component).toBe("runnerClaudeCode");
  });

  it("runs workspace automations on the member subscription of the workspace", () => {
    expect(workspaceAgentFromOnboarding({ codexSubscription: true, subscriptionProvider: "claude" })).toEqual({
      component: "runnerClaudeCode",
      credentialSource: "subscription",
    });
    expect(workspaceAgentFromOnboarding({ codexSubscription: true })).toEqual({
      component: "runnerCodex",
      credentialSource: "subscription",
    });
  });

  it("uses provider priority when the saved agent integration is unavailable", () => {
    const connections = [
      { metadata: { id: "openai", name: "Codex", integrationName: "openai" }, status: { state: "ready" } },
      { metadata: { id: "claude", name: "Claude", integrationName: "claude" }, status: { state: "ready" } },
    ];
    const onboarding = { agentHarness: "AGENT_HARNESS_CLAUDE_CODE" as const, agentIntegrationId: "removed" };
    expect(workspaceAgentFromOnboarding(onboarding, connections)).toEqual({
      component: "runnerClaudeCode",
      credentialSource: "integration",
      credentialIntegrationName: "Claude",
    });
    expect(workspaceAgentFromOnboarding(onboarding, [])).toEqual({ component: "runnerSuperPlane" });
  });

  it("uses concise mode copy for board rows", () => {
    expect(customAutomationModeCopy("manual").trigger).toBe("Manual start on a Verify task");
    expect(customAutomationModeCopy("automatic").action).toBe("Run automation automatically");
    expect(customAutomationModeCopy("scheduled", "backlog").action).toBe("Creates a task");
  });

  it("classifies managed rows by template id and start mode", () => {
    const automations = buildColumnAutomations("verify", {
      columnTitle: "Verify",
      apps: [
        {
          id: "manual-review",
          name: "Security review",
          columnKey: "verify",
          templateId: "custom-verification",
          customAutomationMode: "manual",
        },
        {
          id: "automatic-review",
          name: "Policy review",
          columnKey: "verify",
          displayColumnKey: "backlog",
          templateId: "custom-verification",
          customAutomationMode: "automatic",
        },
        {
          id: "scheduled-review",
          name: "Scheduled review",
          columnKey: "verify",
          templateId: "custom-verification",
          customAutomationMode: "scheduled",
          customAutomationCronExpression: "0 9 * * *",
        },
      ],
    });

    expect(automations).toEqual([
      expect.objectContaining({
        kind: "custom-verification",
        name: "Security review",
        trigger: "Manual start on a Verify task",
      }),
      expect.objectContaining({
        kind: "custom-verification",
        name: "Policy review",
        displayColumnKey: "backlog",
        trigger: "On Verify and new commits",
        action: "Run automation automatically",
      }),
      expect.objectContaining({
        name: "Scheduled review",
        trigger: "On schedule: 0 9 * * *",
      }),
    ]);
  });

  it("names every trigger on a managed row", () => {
    const [automation] = buildColumnAutomations("backlog", {
      columnTitle: "Backlog",
      apps: [
        {
          id: "eslint",
          name: "ESLint tasks",
          columnKey: "backlog",
          templateId: "custom-verification",
          customAutomationTriggers: [{ mode: "scheduled", cronExpression: "0 9 * * *" }, { mode: "automatic" }],
        },
      ],
    });

    expect(automation?.trigger).toBe("On schedule: 0 9 * * *, When a task enters Backlog");
    expect(automation?.canRunNow).toBe(true);
  });

  it("does not offer Run for an automation that only a webhook starts", () => {
    const [automation] = buildColumnAutomations("backlog", {
      columnTitle: "Backlog",
      apps: [
        {
          id: "webhook-intake",
          name: "Webhook intake",
          columnKey: "backlog",
          templateId: "custom-verification",
          customAutomationMode: "webhook",
          customAutomationRunsOnTask: false,
        },
      ],
    });

    expect(automation?.trigger).toBe("When a webhook receives a request");
    expect(automation?.canRunNow).toBeUndefined();
  });

  it.each([
    ["backlog", "leave", false, ["backlog", "phase-0", "verify", "done"]],
    ["verify", "leave", false, ["backlog", "phase-0", "verify", "done"]],
    ["backlog", "automatic", false, ["backlog", "phase-0", "done"]],
    ["verify", "automatic", false, undefined],
    ["backlog", "manual", false, undefined],
    ["backlog", "leave", true, undefined],
    ["backlog", "automatic", true, undefined],
  ] as const)("selects task stage targets for %s/%s (scheduled=%s)", (column, mode, scheduled, targets) => {
    const [automation] = buildColumnAutomations(column, {
      columnTitle: column,
      apps: [
        {
          id: "review",
          columnKey: column,
          templateId: "custom-verification",
          customAutomationMode: mode,
          customAutomationTriggers: scheduled ? [{ mode: "scheduled" }, { mode }] : undefined,
        },
      ],
    });
    expect(automation?.taskStageTargets).toEqual(targets);
  });

  it("lets a person start a Backlog automation that runs with no task", () => {
    const [automation] = buildColumnAutomations("backlog", {
      columnTitle: "Backlog",
      apps: [
        {
          id: "column-run",
          name: "Column run",
          columnKey: "backlog",
          templateId: "custom-verification",
          customAutomationMode: "manual",
          customAutomationRunsOnTask: false,
        },
      ],
    });

    expect(automation?.canRunNow).toBe(true);
  });

  it("opens an existing managed row in the focused editor", () => {
    const automation = buildColumnAutomations("verify", {
      columnTitle: "Verify",
      apps: [
        {
          id: "review-1",
          name: "Security review",
          columnKey: "verify",
          templateId: "custom-verification",
        },
      ],
    })[0]!;

    expect(
      columnAutomationOpenPath(automation, {
        organizationId: "org",
        factoryKey: "workspace",
      }),
    ).toBe("/org/workspaces/workspace?customAutomation=review-1&automationColumn=verify");
  });

  it("reads the setup query and accepts the previous name", () => {
    expect(customAutomationIdFromSearch("?customAutomation=new")).toBeNull();
    expect(customAutomationIdFromSearch("?customAutomation=review-1")).toBe("review-1");
    expect(customAutomationIdFromSearch("?customVerification=review-1")).toBe("review-1");
    expect(customAutomationIdFromSearch("")).toBeUndefined();
  });
});

describe("trigger run context", () => {
  it.each([
    { contexts: ["task"], task: true, board: false },
    { contexts: ["workspace"], task: false, board: true },
    { contexts: ["workspace", "task"], task: true, board: true },
  ])("uses per-trigger contexts before legacy settings: $contexts", ({ contexts, task, board }) => {
    const settings = {
      runsOnTask: !task,
      triggers: [{ startMode: "START_MODE_MANUAL" as const, runContext: contexts }],
    };
    expect(customAutomationAllowsManualStart(settings)).toBe(task);
    const [row] = buildColumnAutomations("verify", {
      columnTitle: "Verify",
      apps: [
        {
          id: "review",
          columnKey: "verify",
          templateId: "custom-verification",
          customAutomationRunsOnTask: !task,
          customAutomationTriggers: [{ mode: "manual", runContext: contexts }],
        },
      ],
    });
    expect(row?.canRunNow === true).toBe(board);
  });

  it("keeps schedule-derived Backlog Run independent of a task-only manual trigger", () => {
    const [row] = buildColumnAutomations("backlog", {
      columnTitle: "Backlog",
      apps: [
        {
          id: "review",
          columnKey: "backlog",
          templateId: "custom-verification",
          customAutomationTriggers: [
            { mode: "manual", runContext: ["task"] },
            { mode: "scheduled", runContext: ["workspace"] },
          ],
        },
      ],
    });
    expect(row?.canRunNow).toBe(true);
  });

  it.each(["manual", "automatic", "leave", "scheduled", "webhook"] as const)(
    "resolves defaults for %s independently",
    (mode) => {
      expect(customAutomationTriggerContexts(newCustomAutomationTrigger(mode))).toEqual(
        mode === "scheduled" || mode === "webhook" ? ["workspace"] : ["task"],
      );
    },
  );
});

describe("webhook triggers", () => {
  it("saves a single webhook trigger with its webhook and reads it back", () => {
    const trigger = newCustomAutomationTrigger("webhook", customAutomationSchedule(), "webhook-1");
    const settings = customAutomationSettingsForTriggers([trigger], customAutomationDraft({}), "webhook");

    expect(settings.startMode).toBe("START_MODE_WEBHOOK");
    expect(settings.triggers?.[0]?.runContext).toEqual(["workspace"]);
    expect(settings.triggers).toEqual([
      expect.objectContaining({ startMode: "START_MODE_WEBHOOK", webhookId: "webhook-1" }),
    ]);
    expect(customAutomationTriggers({ settings })).toEqual([
      expect.objectContaining({ mode: "webhook", webhookId: "webhook-1" }),
    ]);
  });
});
