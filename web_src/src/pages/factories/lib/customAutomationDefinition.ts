import { automationTimeoutSeconds } from "./customAutomationTimeout";
export { automationTimeout } from "./customAutomationTimeout";
import { parseGitHubPullRequestTools } from "./customAutomationPullRequestTools";
import { CORE_SCHEMA, dump, load, YAMLException } from "js-yaml";
import type { FactoriesFactoryAppTemplateAgent } from "@/api-client";
import { hostedModelForPicker, type AutomationHostedModels } from "./customAutomationHostedModels";
import type { PlanningReviewStep } from "../pages/planningReviewMockup";
import {
  AUTOMATION_ICONS,
  customAutomationDraft,
  validAutomationRunLimit,
  RUN_LIMIT_ERROR,
  customAutomationSchedule,
  pullRequestOpenedConfig,
  supportsBoardManual,
  DEFAULT_CUSTOM_AUTOMATION_ICON,
  type CustomAutomationColumn,
  type CustomAutomationTrigger,
  type CustomAutomationRunContext,
  type PROpenedConfig,
} from "./customAutomation";

const automationHarnesses = ["superplane", "claude-code", "codex", "cursor", "openrouter"] as const;
type AutomationHarness = (typeof automationHarnesses)[number];
type AutomationCredentials = { source: "subscription" | "hosted" };
type AutomationAgent = {
  harness?: AutomationHarness;
  model?: string;
  cursor_variant?: string;
  credentials?: AutomationCredentials;
  additional_instructions?: string;
  thinking_level?: string;
  timeout?: string;
  skip_setup_commands?: boolean;
  skip_repository_checkout?: boolean;
};
type AutomationTrigger = { run_context?: CustomAutomationRunContext[] } & (
  | { id?: string; uses: "manual" | "task_enters_stage" | "task_leaves_stage" | "pull_request_updated" }
  | { id?: string; uses: "schedule"; config: { cron: string; timezone?: string } }
  | { id?: string; uses: "webhook"; config: { webhook_id: string } }
  | { id?: string; uses: "pull_request_opened"; config?: PROpenedConfig }
);
type AutomationStep = {
  name: string;
  bash?: string;
  javascript?: string;
  prompt?: string;
  secrets?: string[];
};
export type { AutomationIntegrationBindings } from "./customAutomationIntegrations";
import { parseIntegrationBindings, type AutomationIntegrationBindings } from "./customAutomationIntegrations";

export type AutomationDefinition = {
  integrations?: AutomationIntegrationBindings;
  apiVersion: "v2";
  kind: "Automation";
  name: string;
  icon?: string;
  timeout?: string;
  fleet?: string;
  max_simultaneous_runs?: number;
  inputs?: Record<string, unknown>;
  agent?: AutomationAgent;
  github_pull_request_tools?: string[];
  triggers: AutomationTrigger[];
  steps: AutomationStep[];
};

export function newAutomationDefinition(stage: CustomAutomationColumn): AutomationDefinition {
  return {
    apiVersion: "v2",
    kind: "Automation",
    name: "Custom automation",
    triggers: [{ uses: stage === "verify" ? "manual" : "task_enters_stage" }],
    steps: [],
  };
}

export function automationDefinitionYaml(definition: AutomationDefinition): string {
  return dump(definition, { schema: CORE_SCHEMA, lineWidth: -1, noRefs: true, quotingType: '"' });
}

function loadAutomationYaml(source: string): unknown {
  try {
    return load(source, {
      schema: CORE_SCHEMA,
      listener(event, state) {
        // Aliases return a value without a scalar, sequence, or mapping of their own.
        if (event === "close" && !state.kind && state.result != null) {
          throw new Error("Replace YAML aliases with their values.");
        }
      },
    });
  } catch (error) {
    if (!(error instanceof YAMLException)) throw error;
    throw new Error(`Line ${error.mark.line + 1}, column ${error.mark.column + 1} · ${error.reason}`, {
      cause: error,
    });
  }
}

export function parseAutomationForCanvas(source: string, stage: CustomAutomationColumn): AutomationDefinition {
  const document = mapping(loadAutomationYaml(source), "Automation", [
    "apiVersion",
    "kind",
    "name",
    "icon",
    "timeout",
    "fleet",
    "max_simultaneous_runs",
    "inputs",
    "agent",
    "github_pull_request_tools",
    "integrations",
    "triggers",
    "steps",
  ]);
  if (document.apiVersion !== "v2") problem("apiVersion", "Use v2.");
  if (document.kind !== "Automation") problem("kind", "Use Automation.");
  const name = singleLine(document.name, "name");
  const icon = optionalText(document.icon, "icon");
  if (icon !== undefined && !AUTOMATION_ICONS.some((key) => key === icon)) {
    problem("icon", "Choose an icon from the automation icon picker.");
  }
  const limit = document.max_simultaneous_runs;
  if (limit !== undefined && !validAutomationRunLimit(limit)) problem("max_simultaneous_runs", RUN_LIMIT_ERROR);
  const timeout = optionalText(document.timeout, "timeout");
  automationTimeoutSeconds(timeout, "timeout");
  const triggers = nonemptyList(document.triggers, "triggers").map((trigger, index) =>
    parseTrigger(trigger, `triggers[${index}]`, stage),
  );
  validateTriggerIdentities(triggers);
  const agent = document.agent === undefined ? undefined : parseAgent(document.agent);
  if (
    timeout !== undefined &&
    agent?.timeout !== undefined &&
    automationTimeoutSeconds(timeout, "timeout") !== automationTimeoutSeconds(agent.timeout, "agent.timeout")
  ) {
    problem("agent.timeout", "Use one timeout value for this automation.");
  }
  const steps = document.steps;
  if (!Array.isArray(steps)) problem("steps", "Enter a list of steps.");
  return {
    apiVersion: "v2",
    kind: "Automation",
    name,
    icon,
    timeout,
    fleet: optionalText(document.fleet, "fleet"),
    max_simultaneous_runs: limit,
    // Preserve declarations for YAML edits. The server validates their contract.
    inputs: document.inputs === undefined ? undefined : mapping(document.inputs, "inputs"),
    integrations: parseIntegrationBindings(document.integrations),
    github_pull_request_tools: parseGitHubPullRequestTools(document.github_pull_request_tools),
    agent,
    triggers,
    steps: steps.map(parseStep),
  };
}

function parseTrigger(value: unknown, path: string, stage: CustomAutomationColumn): AutomationTrigger {
  const trigger = mapping(value, path, ["id", "uses", "config", "run_context"]);
  const id = optionalText(trigger.id, `${path}.id`);
  const run_context = parseTriggerContexts(trigger.run_context, trigger.uses, `${path}.run_context`, stage);
  switch (trigger.uses) {
    case "schedule":
      if (stage.startsWith("custom-")) problem(`${path}.uses`, "Schedule triggers are not supported in custom stages.");
      return { ...parseScheduleTrigger(trigger.config, id, path), run_context };
    case "webhook":
      return { ...parseWebhookTrigger(trigger.config, id, path), run_context };
    case "pull_request_opened":
      return { id, uses: trigger.uses, run_context, config: parsePullRequestOpenedConfig(trigger.config, path) };
    case "pull_request_updated":
      break;
    case "task_enters_stage":
      if (stage === "verify") problem(`${path}.uses`, "Use pull_request_updated in Verify.");
      break;
    case "task_leaves_stage":
      if (stage.startsWith("custom-")) problem(`${path}.uses`, "This trigger is not supported in custom stages.");
      break;
    case "manual":
      break;
    default:
      problem(`${path}.uses`, "Choose a supported trigger.");
  }
  if (trigger.config !== undefined) problem(`${path}.config`, "This trigger does not support configuration.");
  return { id, uses: trigger.uses, run_context };
}

function parsePullRequestOpenedConfig(value: unknown, path: string) {
  if (value === undefined) return undefined;
  const keys = ["include_drafts", "only_org_members"];
  const config = mapping(value, `${path}.config`, [...keys, "repositories"]);
  for (const key of keys) {
    if (config[key] !== undefined && typeof config[key] !== "boolean")
      problem(`${path}.config.${key}`, "Use true or false.");
  }
  if (config.repositories !== undefined) {
    const field = `${path}.config.repositories`;
    const seen = new Set<string>();
    nonemptyList(config.repositories, field).forEach((repository, index) => {
      const entry = `${field}[${index}]`;
      if (typeof repository !== "string" || !/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(repository)) {
        problem(entry, "Enter a full repository name, such as acme/app.");
      }
      const canonical = repository.toLowerCase();
      if (seen.has(canonical)) problem(entry, "Select each repository once.");
      seen.add(canonical);
    });
  }
  return config as PROpenedConfig;
}

function parseTriggerContexts(
  value: unknown,
  uses: unknown,
  path: string,
  stage: CustomAutomationColumn,
): CustomAutomationRunContext[] | undefined {
  if (value === undefined) return undefined;
  const supported =
    uses === "manual"
      ? ["task", "workspace"]
      : uses === "schedule" || uses === "webhook" || uses === "pull_request_opened"
        ? ["workspace"]
        : ["task"];
  const contexts = nonemptyList(value, path).map((context, index) => {
    if (context !== "task" && context !== "workspace") problem(`${path}[${index}]`, "Use task or workspace.");
    if (!supported.includes(context)) problem(`${path}[${index}]`, "This trigger does not support this run context.");
    if (uses === "manual" && context === "workspace" && !supportsBoardManual(stage)) {
      problem(`${path}[${index}]`, "This stage requires a task for manual launches.");
    }
    return context;
  });
  if (new Set(contexts).size !== contexts.length) problem(path, "Use each run context once.");
  return contexts;
}

function parseScheduleTrigger(value: unknown, id: string | undefined, path: string): AutomationTrigger {
  const config = mapping(value, `${path}.config`, ["cron", "timezone"]);
  const cron = singleLine(config.cron, `${path}.config.cron`);
  if (![5, 6].includes(cron.trim().split(/\s+/).length)) {
    problem(`${path}.config.cron`, "Enter a cron expression with five or six fields.");
  }
  const timezone = optionalText(config.timezone, `${path}.config.timezone`);
  if (
    timezone !== undefined &&
    (!/^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$/.test(timezone) ||
      !Number.isFinite(Number(timezone)) ||
      Number(timezone) < -12 ||
      Number(timezone) > 14)
  ) {
    problem(`${path}.config.timezone`, 'Use a UTC offset from -12 through 14, such as "5.5".');
  }
  return { id, uses: "schedule", config: { cron, timezone } };
}

function parseWebhookTrigger(value: unknown, id: string | undefined, path: string): AutomationTrigger {
  const config = mapping(value, `${path}.config`, ["webhook_id"]);
  return { id, uses: "webhook", config: { webhook_id: singleLine(config.webhook_id, `${path}.config.webhook_id`) } };
}

function validateTriggerIdentities(triggers: AutomationTrigger[]) {
  const ids = new Set<string>();
  const events = new Set<string>();
  const webhooks = new Set<string>();
  triggers.forEach((trigger, index) => {
    const { id, uses } = trigger;
    const path = `triggers[${index}]`;
    if (trigger.uses === "webhook") {
      if (webhooks.has(trigger.config.webhook_id)) problem(`${path}.config.webhook_id`, "Use each webhook once.");
      webhooks.add(trigger.config.webhook_id);
    } else if (uses !== "schedule") {
      if (events.has(uses)) problem(`${path}.uses`, "Use this trigger once.");
      events.add(uses);
    }
    if (id) {
      if (ids.has(id)) problem(`${path}.id`, "Use a unique trigger ID.");
      ids.add(id);
    }
  });
}

function parseAgent(value: unknown): AutomationAgent {
  const entry = mapping(value, "agent", [
    "harness",
    "cursor_variant",
    "model",
    "credentials",
    "additional_instructions",
    "thinking_level",
    "timeout",
    "skip_setup_commands",
    "skip_repository_checkout",
  ]);
  const harness = automationHarnesses.find((name) => name === entry.harness);
  if (entry.harness !== undefined && !harness) {
    problem("agent.harness", "Choose a supported agent.");
  }
  if (entry.additional_instructions !== undefined && typeof entry.additional_instructions !== "string")
    problem("agent.additional_instructions", "Enter a string.");
  const timeout = optionalText(entry.timeout, "agent.timeout");
  automationTimeoutSeconds(timeout, "agent.timeout");
  validateCursorAgent(entry);
  return {
    harness,
    model: optionalText(entry.model, "agent.model"),
    cursor_variant: optionalText(entry.cursor_variant, "agent.cursor_variant"),
    credentials: entry.credentials === undefined ? undefined : parseAgentCredentials(entry.credentials, harness),
    additional_instructions: entry.additional_instructions,
    thinking_level: optionalText(entry.thinking_level, "agent.thinking_level"),
    timeout,
    skip_setup_commands: optionalBoolean(entry.skip_setup_commands, "agent.skip_setup_commands"),
    skip_repository_checkout: optionalBoolean(entry.skip_repository_checkout, "agent.skip_repository_checkout"),
  };
}

function validateCursorAgent(entry: Record<string, unknown>) {
  const hasVariant = entry.cursor_variant !== undefined;
  if (hasVariant && entry.model === undefined) problem("agent.model", "Select a model for the Grok Build variant.");
  if (hasVariant && entry.harness !== undefined && entry.harness !== "cursor") {
    problem("agent.cursor_variant", "Only Grok Build supports this variant.");
  }
  if ((hasVariant || entry.harness === "cursor") && entry.thinking_level !== undefined) {
    problem("agent.thinking_level", "Grok Build does not support a thinking level. Select a variant.");
  }
}

function parseAgentCredentials(value: unknown, harness?: AutomationHarness): AutomationCredentials {
  const credentials = mapping(value, "agent.credentials", ["source", "name"]);
  if (credentials.source === "integration") {
    problem("agent.credentials.source", "Open Models in workspace settings to change the model source.");
  }
  if (credentials.name !== undefined) {
    problem("agent.credentials.name", "Open Models in workspace settings to change the model source.");
  }
  if (harness === undefined) problem("agent.harness", "Select a harness for explicit credentials.");
  if (harness === "superplane") problem("agent.credentials", "SuperPlane uses workspace credentials.");
  if (credentials.source === "subscription") {
    if (harness !== "codex" && harness !== "claude-code" && harness !== "cursor") {
      problem("agent.credentials.source", "This harness does not support member subscriptions.");
    }
    return { source: "subscription" };
  }
  if (harness === "cursor") problem("agent.credentials.source", "Grok Build requires a member subscription.");
  if (credentials.source === "hosted") return { source: "hosted" };
  return problem("agent.credentials.source", "Use hosted or subscription.");
}

function parseStep(value: unknown, index: number): AutomationStep {
  const path = `steps[${index}]`;
  const entry = mapping(value, path, ["name", "bash", "prompt", "javascript", "secrets"]);
  const name = singleLine(entry.name, `${path}.name`);
  const bash = optionalText(entry.bash, `${path}.bash`);
  const javascript = optionalText(entry.javascript, `${path}.javascript`);
  const prompt = optionalText(entry.prompt, `${path}.prompt`);
  if ([bash, prompt, javascript].filter((action) => action !== undefined).length !== 1) {
    problem(path, "Enter exactly one of bash, prompt, or javascript.");
  }
  if (entry.secrets === undefined) return { name, bash, prompt, javascript };
  if (prompt !== undefined) problem(`${path}.secrets`, "Only Bash and JavaScript steps can reference secrets.");
  if (!Array.isArray(entry.secrets)) problem(`${path}.secrets`, "Enter a list of secret names.");
  const secrets = entry.secrets.map((secret, i) => singleLine(secret, `${path}.secrets[${i}]`));
  if (secrets.length !== new Set(secrets).size) problem(`${path}.secrets`, "Use each secret name once.");
  return { name, bash, javascript, secrets };
}

function mapping(value: unknown, path: string, fields?: string[]): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) problem(path, "Enter a mapping.");
  for (const field of Object.keys(value)) {
    if (fields && !fields.includes(field)) {
      const replacements: Record<string, string> = {
        use: "uses",
        utc_offset: "timezone",
        timeout_seconds: "timeout",
        execution_timeout_seconds: "timeout",
        runs_on_task: "triggers[].run_context",
        instructions: "additional_instructions",
      };
      const replacement =
        path === "Automation" && (field === "skip_setup_commands" || field === "skip_repository_checkout")
          ? `agent.${field}`
          : replacements[field];
      problem(
        `${path}.${field}`,
        replacement ? `Use ${replacement} instead of ${field}.` : "Remove the unknown field.",
      );
    }
  }
  return value as Record<string, unknown>;
}

function nonemptyList(value: unknown, path: string): unknown[] {
  if (!Array.isArray(value) || !value.length) problem(path, "Enter a list with at least one item.");
  return value;
}

function text(value: unknown, path: string): string {
  if (typeof value !== "string" || !value.trim()) problem(path, "Enter a nonblank string.");
  return value;
}

function optionalText(value: unknown, path: string): string | undefined {
  return value === undefined ? undefined : text(value, path);
}

function optionalBoolean(value: unknown, path: string): boolean | undefined {
  if (value === undefined) return undefined;
  if (typeof value !== "boolean") problem(path, "Use true or false.");
  return value;
}

function singleLine(value: unknown, path: string): string {
  const string = text(value, path);
  if (/[\r\n]/.test(string)) problem(path, "Enter a single line to use the visual editor.");
  return string;
}

function problem(path: string, reason: string): never {
  throw new Error(`${path} · ${reason}`);
}

export function automationDefinitionCanvas(
  definition: AutomationDefinition,
  agent?: FactoriesFactoryAppTemplateAgent,
  customProvider = false,
  hosted?: AutomationHostedModels,
) {
  const draft = customAutomationDraft(
    {
      settings: {
        agent: {
          ...agent,
          model:
            agent?.component === "runnerCursor" || definition.agent?.harness === "cursor"
              ? definition.agent?.model
              : hostedModelForPicker(definition.agent?.model, hosted),
          cursorVariant: definition.agent?.cursor_variant,
        },
        fleetId: definition.fleet,
        maxSimultaneousRuns: definition.max_simultaneous_runs,
        executionTimeoutSeconds: automationTimeoutSeconds(definition.timeout ?? definition.agent?.timeout, "timeout"),
        skipSetupCommands: definition.agent?.skip_setup_commands,
        skipRepositoryCheckout: definition.agent?.skip_repository_checkout,
        steps: definition.steps.map((step) => ({
          name: step.name,
          type:
            step.bash !== undefined ? "TYPE_BASH" : step.javascript !== undefined ? "TYPE_JAVASCRIPT" : "TYPE_PROMPT",
          command: step.bash ?? step.javascript,
          prompt: step.prompt,
          secrets: step.secrets,
        })),
      },
    },
    customProvider,
  );
  return {
    name: definition.name,
    icon: definition.icon ?? DEFAULT_CUSTOM_AUTOMATION_ICON,
    triggers: definition.triggers.map(canvasTrigger),
    draft,
  };
}

function canvasTrigger(trigger: AutomationTrigger, index: number): CustomAutomationTrigger {
  return {
    id: trigger.id === undefined ? `implicit:${index}` : `public:${trigger.id}`,
    publicId: trigger.id,
    runContext: trigger.run_context,
    mode:
      trigger.uses === "schedule"
        ? "scheduled"
        : trigger.uses === "webhook"
          ? "webhook"
          : trigger.uses === "manual"
            ? "manual"
            : trigger.uses === "task_leaves_stage"
              ? "leave"
              : trigger.uses === "pull_request_opened"
                ? "pr_opened"
                : trigger.uses === "pull_request_updated"
                  ? "pr_updated"
                  : "automatic",
    schedule:
      trigger.uses === "schedule"
        ? { cronExpression: trigger.config.cron, utcOffset: Number(trigger.config.timezone ?? "0") }
        : customAutomationSchedule(),
    ...(trigger.uses === "webhook" ? { webhookId: trigger.config.webhook_id } : {}),
    ...(trigger.uses === "pull_request_opened"
      ? {
          includeDrafts: trigger.config?.include_drafts,
          onlyOrgMembers: trigger.config?.only_org_members,
          repositories: trigger.config?.repositories,
        }
      : {}),
  };
}

export function automationDefinitionTriggers(
  triggers: CustomAutomationTrigger[],
  stage: CustomAutomationColumn,
  original: ReadonlyMap<string, AutomationTrigger> = new Map(),
): AutomationTrigger[] {
  return triggers.map((trigger) => {
    const { id, publicId, mode, schedule, webhookId, runContext } = trigger;
    const fields = { id: publicId, run_context: runContext };
    const previous = original.get(id);
    if (mode === "webhook") return { ...fields, uses: "webhook", config: { webhook_id: webhookId ?? "" } };
    if (mode === "pr_opened") {
      const previousConfig = previous?.uses === "pull_request_opened" ? previous.config : undefined;
      return { ...fields, uses: "pull_request_opened", config: pullRequestOpenedConfig(trigger, previousConfig) };
    }
    if (mode === "scheduled") {
      return {
        ...fields,
        uses: "schedule",
        config: {
          cron: schedule.cronExpression,
          timezone:
            previous?.uses === "schedule" && Number(previous.config.timezone ?? "0") === schedule.utcOffset
              ? previous.config.timezone
              : String(schedule.utcOffset),
        },
      };
    }
    if (mode === "manual") return { ...fields, uses: "manual" };
    if (mode === "leave") return { ...fields, uses: "task_leaves_stage" };
    return {
      ...fields,
      uses: mode === "pr_updated" || stage === "verify" ? "pull_request_updated" : "task_enters_stage",
    };
  });
}

export function automationDefinitionSteps(steps: PlanningReviewStep[]): AutomationStep[] {
  return steps.map((step) => ({
    name: step.name,
    bash: step.type === "bash" ? (step.command ?? "") : undefined,
    prompt: step.type === "prompt" ? (step.prompt ?? "") : undefined,
    javascript: step.type === "javascript" ? (step.command ?? "") : undefined,
    secrets: step.type !== "prompt" ? step.secrets : undefined,
  }));
}
