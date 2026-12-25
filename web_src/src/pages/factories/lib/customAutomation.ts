import type {
  FactoriesFactoryCustomAutomation,
  FactoriesFactoryCustomAutomationSettings,
  FactoriesFactoryCustomAutomationStep,
  FactoriesFactoryOnboarding,
  OrganizationsIntegration,
  FactoryCustomAutomationStartTrigger,
  FactoryCustomAutomationStartMode,
} from "@/api-client";

import { configuredWorkspaceSubscription } from "@/lib/subscriptionAssignment";
import type { PlanningReviewDraft, PlanningReviewStep } from "../pages/planningReviewMockup";

export const RUN_LIMIT_ERROR = "Enter a whole number from 1 to 2147483647 for maximum simultaneous runs.";

export function validAutomationRunLimit(value: unknown): value is number {
  return typeof value === "number" && Number.isInteger(value) && value >= 1 && value <= 2147483647;
}

export const CUSTOM_AUTOMATION_TEMPLATE_ID = "custom-verification";

export type CustomAutomationMode =
  | "manual"
  | "automatic"
  | "scheduled"
  | "leave"
  | "webhook"
  | "pr_opened"
  | "pr_updated";
const CUSTOM_AUTOMATION_START_MODES: Record<CustomAutomationMode, FactoryCustomAutomationStartMode> = {
  manual: "START_MODE_MANUAL",
  automatic: "START_MODE_AUTOMATIC",
  scheduled: "START_MODE_SCHEDULED",
  leave: "START_MODE_ON_LEAVE",
  webhook: "START_MODE_WEBHOOK",
  pr_opened: "START_MODE_PR_OPENED",
  pr_updated: "START_MODE_PR_UPDATED",
};
export type CustomAutomationSchedule = { cronExpression: string; utcOffset: number };
export type CustomAutomationColumn = "backlog" | "implement" | "verify" | "done" | `custom-${string}`;

export function supportsBoardManual(column: string | undefined): boolean {
  return (
    column === "backlog" ||
    column === "implement" ||
    column === "verify" ||
    (column !== undefined && column.startsWith("custom-") && column.length > "custom-".length)
  );
}

export function customAutomationColumn(value: string | null | undefined): CustomAutomationColumn {
  if (
    value === "backlog" ||
    value === "implement" ||
    value === "done" ||
    value === "verify" ||
    value?.startsWith("custom-")
  ) {
    return value as CustomAutomationColumn;
  }
  return "verify";
}

export function customAutomationColumnLabel(column: CustomAutomationColumn): string {
  if (column.startsWith("custom-")) return "this stage";
  switch (column) {
    case "backlog":
      return "Backlog";
    case "implement":
      return "Implement";
    case "done":
      return "Done";
    default:
      return "Verify";
  }
}
export type CustomAutomationRunContext = "task" | "workspace";

export type CustomAutomationTrigger = {
  id: string;
  publicId?: string;
  runContext?: CustomAutomationRunContext[];
  mode: CustomAutomationMode;
  schedule: CustomAutomationSchedule;
  webhookId?: string;
  includeDrafts?: boolean;
  onlyOrgMembers?: boolean;
  repositories?: string[];
  orgMembershipWarning?: string;
};

export type PROpenedConfig = { include_drafts?: boolean; only_org_members?: boolean; repositories?: string[] };

export function pullRequestOpenedConfig(
  { includeDrafts, onlyOrgMembers, repositories }: CustomAutomationTrigger,
  saved?: PROpenedConfig,
): PROpenedConfig | undefined {
  const config: PROpenedConfig = {
    include_drafts: includeDrafts ?? saved?.include_drafts,
    only_org_members: onlyOrgMembers ?? saved?.only_org_members,
    repositories,
  };
  return Object.values(config).some((value) => value !== undefined) ? config : undefined;
}

export function newCustomAutomationTrigger(
  mode: CustomAutomationMode = "manual",
  schedule: CustomAutomationSchedule = customAutomationSchedule(),
  webhookId?: string,
  runContext?: CustomAutomationRunContext[],
): CustomAutomationTrigger {
  return { id: crypto.randomUUID(), mode, schedule, runContext, ...(webhookId ? { webhookId } : {}) };
}

export function customAutomationTriggers(automation?: FactoriesFactoryCustomAutomation): CustomAutomationTrigger[] {
  const saved = automation?.settings?.triggers;
  if (saved && saved.length > 0) {
    return saved.map((trigger) => ({
      ...newCustomAutomationTrigger(
        customAutomationMode(trigger.startMode),
        trigger.startMode === "START_MODE_SCHEDULED"
          ? {
              cronExpression: trigger.schedule?.cronExpression ?? "",
              utcOffset: trigger.schedule?.utcOffset ?? 0,
            }
          : customAutomationSchedule(),
        trigger.webhookId,
        apiTriggerRunContexts(trigger, automation?.settings),
      ),
      includeDrafts: trigger.includeDrafts,
      onlyOrgMembers: trigger.onlyOrgMembers,
      repositories:
        trigger.allRepositories === false || trigger.repositories?.length ? (trigger.repositories ?? []) : undefined,
      orgMembershipWarning: trigger.orgMembershipWarning,
    }));
  }
  return [
    newCustomAutomationTrigger(
      customAutomationMode(automation?.settings?.startMode),
      customAutomationSchedule(automation),
      undefined,
      apiTriggerRunContexts({ startMode: automation?.settings?.startMode }, automation?.settings),
    ),
  ];
}

export function customAutomationAllowsManualStart(settings?: FactoriesFactoryCustomAutomationSettings): boolean {
  const triggers = settings?.triggers?.length ? settings.triggers : [{ startMode: settings?.startMode }];
  return triggers.some(
    (trigger) =>
      customAutomationMode(trigger.startMode) === "manual" && apiTriggerRunContexts(trigger, settings).includes("task"),
  );
}

function apiTriggerRunContexts(
  trigger: FactoryCustomAutomationStartTrigger,
  settings?: FactoriesFactoryCustomAutomationSettings,
): CustomAutomationRunContext[] {
  if (trigger.runContext?.length) {
    return trigger.runContext.filter(
      (context): context is CustomAutomationRunContext => context === "task" || context === "workspace",
    );
  }
  const mode = customAutomationMode(trigger.startMode);
  if (mode === "manual" && settings?.runsOnTask === false) return ["workspace"];
  return customAutomationTriggerContexts({ mode });
}

export function customAutomationTriggerContexts(
  trigger: Pick<CustomAutomationTrigger, "mode" | "runContext">,
): CustomAutomationRunContext[] {
  if (trigger.runContext) return trigger.runContext;
  const workspace = trigger.mode === "scheduled" || trigger.mode === "webhook" || trigger.mode === "pr_opened";
  return [workspace ? "workspace" : "task"];
}

export function customAutomationSchedule(automation?: FactoriesFactoryCustomAutomation): CustomAutomationSchedule {
  if (automation?.settings?.startMode === "START_MODE_SCHEDULED") {
    return {
      cronExpression: automation.settings.schedule?.cronExpression ?? "",
      utcOffset: automation.settings.schedule?.utcOffset ?? 0,
    };
  }
  return { cronExpression: "0 9 * * *", utcOffset: -new Date().getTimezoneOffset() / 60 };
}
export type ManualCustomAutomation = {
  id: string;
  name: string;
  icon?: string;
  columnKey?: CustomAutomationColumn;
};

export const AUTOMATION_ICONS = [
  "sparkles",
  "shield-check",
  "search",
  "bug",
  "file-code",
  "code",
  "terminal",
  "eye",
  "gauge",
  "git-pull-request",
  "cpu",
  "circle-check",
  "activity",
  "alarm-clock",
  "archive",
  "bell",
  "bolt",
  "book",
  "box",
  "boxes",
  "braces",
  "calendar",
  "camera",
  "chart-line",
  "check",
  "clock",
  "cloud",
  "cog",
  "component",
  "container",
  "database",
  "factory",
  "file-json",
  "file-text",
  "fingerprint",
  "flag",
  "folder",
  "git-branch",
  "git-commit",
  "git-merge",
  "globe",
  "key",
  "layers",
  "lock",
  "message-square",
  "network",
  "package",
  "rocket",
] as const;

export const DEFAULT_CUSTOM_AUTOMATION_ICON = "sparkles";
export const DEFAULT_CUSTOM_AUTOMATION_TIMEOUT_SECONDS = 3600;

export function customAutomationMode(value: FactoryCustomAutomationStartMode | undefined): CustomAutomationMode {
  if (value === "START_MODE_SCHEDULED") return "scheduled";
  if (value === "START_MODE_ON_LEAVE") return "leave";
  if (value === "START_MODE_WEBHOOK") return "webhook";
  if (value === "START_MODE_PR_OPENED") return "pr_opened";
  if (value === "START_MODE_PR_UPDATED") return "pr_updated";
  return value === "START_MODE_AUTOMATIC" ? "automatic" : "manual";
}

export function customAutomationModeCopy(
  mode: CustomAutomationMode,
  columnKey: CustomAutomationColumn = "verify",
): {
  trigger: string;
  action: string;
} {
  if (mode === "pr_opened") {
    return { trigger: "On PR opened", action: "Run automation in the workspace without a task" };
  }
  if (mode === "pr_updated") {
    return { trigger: "Every pull request commit", action: "Run on a task in this stage" };
  }
  if (mode === "scheduled") {
    return {
      trigger: "On schedule",
      action: columnKey === "backlog" ? "Creates a task" : "Run automation on the repository default branch",
    };
  }
  if (mode === "webhook") {
    return {
      trigger: "When a webhook receives a request",
      action: columnKey === "backlog" ? "Creates a task" : "Run automation with the request body",
    };
  }
  if (mode === "leave") {
    return {
      trigger: `When a task leaves ${customAutomationColumnLabel(columnKey)}`,
      action: "Run automation automatically",
    };
  }
  if (mode === "automatic") {
    return {
      trigger:
        columnKey === "verify"
          ? "On Verify and new commits"
          : `When a task enters ${customAutomationColumnLabel(columnKey)}`,
      action: "Run automation automatically",
    };
  }
  return {
    trigger: `Manual start on a ${customAutomationColumnLabel(columnKey)} task`,
    action: "Run automation on demand",
  };
}

const integrationAgentComponents = new Map([
  ["claude", "runnerClaudeCode"],
  ["openai", "runnerCodex"],
  ["openrouter", "runnerOpenRouter"],
  ["customLlm", "runnerOpenRouter"],
]);

const subscriptionComponents = { cursor: "runnerCursor", claude: "runnerClaudeCode", codex: "runnerCodex" } as const;

export function workspaceAgentFromOnboarding(
  onboarding?: FactoriesFactoryOnboarding,
  connections?: OrganizationsIntegration[],
): FactoriesFactoryCustomAutomationSettings["agent"] {
  if (!onboarding) return undefined;
  const subscription = configuredWorkspaceSubscription(onboarding);
  if (subscription) return { component: subscriptionComponents[subscription], credentialSource: "subscription" };
  const hosted = { component: "runnerSuperPlane" };
  if (!onboarding.agentIntegrationId && onboarding.agentHarness === "AGENT_HARNESS_SUPERPLANE") return hosted;
  if (!connections) return undefined;
  const ready = connections.filter(
    ({ metadata, status }) =>
      status?.state === "ready" && integrationAgentComponents.has(metadata?.integrationName ?? ""),
  );
  let selected = ready.find(({ metadata }) => metadata?.id === onboarding.agentIntegrationId);
  if (!selected && onboarding.agentHarness !== "AGENT_HARNESS_SUPERPLANE") {
    selected = preferredAgentIntegration(ready);
  }
  const component = integrationAgentComponents.get(selected?.metadata?.integrationName ?? "");
  if (!component) return hosted;
  return { component, credentialSource: "integration", credentialIntegrationName: selected?.metadata?.name };
}

function preferredAgentIntegration(connections: OrganizationsIntegration[]): OrganizationsIntegration | undefined {
  // Use the same integration priority as existing custom automations in older workspaces.
  for (const provider of integrationAgentComponents.keys()) {
    const selected = connections.find(({ metadata }) => metadata?.integrationName === provider);
    if (selected) return selected;
  }
  return undefined;
}

export function customAutomationDraft(
  automation?: FactoriesFactoryCustomAutomation,
  customProvider = false,
): PlanningReviewDraft {
  const settings = automation?.settings;
  const steps = customAutomationDraftSteps(settings);
  return {
    title: automation?.automation?.name?.trim() || "Custom automation",
    components: [
      {
        id: "custom-automation-agent",
        title: "Automation agent",
        description: "Run the configured automation steps.",
        expanded: true,
        component: settings?.agent?.component,
        configuration: customAutomationDraftConfiguration(settings, steps, customProvider),
        concurrency: { max: settings?.maxSimultaneousRuns?.toString() ?? "", key: "" },
      },
    ],
  };
}

function customAutomationDraftConfiguration(
  settings: FactoriesFactoryCustomAutomationSettings | undefined,
  steps: PlanningReviewStep[],
  customProvider: boolean,
): PlanningReviewDraft["components"][number]["configuration"] {
  const { agent, fleetId, executionTimeoutSeconds, skipSetupCommands, skipRepositoryCheckout } = settings ?? {};
  return {
    model: agent?.model ?? "",
    ...(agent?.cursorVariant ? { cursorVariant: agent.cursorVariant } : {}),
    credentials: customAutomationCredentials(agent),
    ...(customProvider ? { llmProvider: "custom" } : {}),
    steps,
    machineType: fleetId || "e1-large-amd64",
    executionTimeoutSeconds: customAutomationTimeout(executionTimeoutSeconds),
    skipSetupCommands: skipSetupCommands === true,
    skipRepositoryCheckout: skipRepositoryCheckout === true,
  };
}

export function customAutomationCredentials(agent: FactoriesFactoryCustomAutomationSettings["agent"]) {
  return agent?.credentialSource
    ? { source: agent.credentialSource, integration: { name: agent.credentialIntegrationName } }
    : undefined;
}

export function customAutomationSettings(
  mode: CustomAutomationMode,
  draft: PlanningReviewDraft,
  icon = DEFAULT_CUSTOM_AUTOMATION_ICON,
  schedule?: CustomAutomationSchedule,
): FactoriesFactoryCustomAutomationSettings {
  const component = draft.components[0];
  const configuration = component?.configuration ?? {};
  const steps = Array.isArray(configuration.steps) ? (configuration.steps as PlanningReviewStep[]) : [];
  return {
    startMode: CUSTOM_AUTOMATION_START_MODES[mode],
    ...(mode === "scheduled" ? { schedule } : {}),
    icon,
    maxSimultaneousRuns: Number(component?.concurrency.max || 1),
    fleetId: typeof configuration.machineType === "string" ? configuration.machineType : undefined,
    executionTimeoutSeconds: customAutomationTimeout(configuration.executionTimeoutSeconds),
    skipSetupCommands: configuration.skipSetupCommands === true,
    skipRepositoryCheckout: configuration.skipRepositoryCheckout === true,
    agent: customAutomationAgentSettings(component),
    steps: steps.map(stepToApi),
  };
}

function customAutomationAgentSettings(
  component: PlanningReviewDraft["components"][number] | undefined,
): FactoriesFactoryCustomAutomationSettings["agent"] {
  if (!component?.component) return undefined;

  const configuration = component.configuration ?? {};
  const credentials = configuration.credentials as { source?: string; integration?: { name?: string } } | undefined;
  const superPlaneAgent = component.component === "runnerSuperPlane";
  return {
    component: component.component,
    model: typeof configuration.model === "string" ? configuration.model : "",
    ...(component.component === "runnerCursor" && typeof configuration.cursorVariant === "string"
      ? { cursorVariant: configuration.cursorVariant }
      : {}),
    ...(!superPlaneAgent && credentials?.source
      ? { credentialSource: credentials.source, credentialIntegrationName: credentials.integration?.name }
      : {}),
  };
}

function customAutomationDraftSteps(
  settings: FactoriesFactoryCustomAutomationSettings | undefined,
): PlanningReviewStep[] {
  if (settings) {
    return (settings.steps ?? []).map(stepFromApi);
  }
  return [
    {
      name: "Hello world",
      type: "bash",
      command: 'echo "hello world"',
    },
  ];
}

function customAutomationTimeout(value: unknown): number {
  return typeof value === "number" && value > 0 ? value : DEFAULT_CUSTOM_AUTOMATION_TIMEOUT_SECONDS;
}

function stepFromApi(step: FactoriesFactoryCustomAutomationStep): PlanningReviewStep {
  return {
    name: step.name ?? "",
    type: step.type === "TYPE_BASH" ? "bash" : step.type === "TYPE_JAVASCRIPT" ? "javascript" : "prompt",
    prompt: step.prompt,
    command: step.command,
    secrets: step.secrets,
  };
}

export function customAutomationSettingsForTriggers(
  triggers: CustomAutomationTrigger[],
  draft: PlanningReviewDraft,
  icon = DEFAULT_CUSTOM_AUTOMATION_ICON,
): FactoriesFactoryCustomAutomationSettings {
  const current = triggers.length > 0 ? triggers : [newCustomAutomationTrigger()];
  const scheduled = current.filter((trigger) => trigger.mode === "scheduled");
  const primary = current.some((trigger) => trigger.mode === "automatic")
    ? "automatic"
    : current.some((trigger) => trigger.mode === "pr_updated")
      ? "pr_updated"
      : current.some((trigger) => trigger.mode === "leave")
        ? "leave"
        : scheduled.length > 0
          ? "scheduled"
          : current.some((trigger) => trigger.mode === "webhook")
            ? "webhook"
            : current.some((trigger) => trigger.mode === "pr_opened")
              ? "pr_opened"
              : "manual";
  const settings = customAutomationSettings(primary, draft, icon, scheduled[0]?.schedule);
  return { ...settings, triggers: current.map(triggerToApi) };
}

function triggerToApi(trigger: CustomAutomationTrigger): FactoryCustomAutomationStartTrigger {
  return {
    startMode: CUSTOM_AUTOMATION_START_MODES[trigger.mode],
    runContext: customAutomationTriggerContexts(trigger),
    schedule: trigger.mode === "scheduled" ? trigger.schedule : undefined,
    ...(trigger.mode === "webhook" ? { webhookId: trigger.webhookId ?? "" } : {}),
    ...(trigger.mode === "pr_opened"
      ? {
          includeDrafts: trigger.includeDrafts,
          onlyOrgMembers: trigger.onlyOrgMembers,
          repositories: trigger.repositories,
          allRepositories: trigger.repositories === undefined,
        }
      : {}),
  };
}

function stepToApi(step: PlanningReviewStep): FactoriesFactoryCustomAutomationStep {
  return {
    name: step.name,
    type: step.type === "bash" ? "TYPE_BASH" : step.type === "javascript" ? "TYPE_JAVASCRIPT" : "TYPE_PROMPT",
    prompt: step.type === "prompt" ? (step.prompt ?? "") : undefined,
    command: step.type !== "prompt" ? (step.command ?? "") : undefined,
    secrets: step.secrets,
  };
}

export const JAVASCRIPT_STEP_TEMPLATE = `import superplane from "@superplane/sdk";

if (process.env.SUPERPLANE_TASK_ID) {
  await superplane.artifacts.add({
    type: "markdown",
    title: "Automation result",
    body: "The JavaScript step completed.",
  });
  console.log("Saved the task report.");
} else {
  const { tasks } = await superplane.tasks.list({ state: "open", limit: 10 });
  console.log(tasks);
}
`;
