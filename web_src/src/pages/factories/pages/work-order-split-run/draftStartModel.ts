import type { FactoriesListFactoryLineRunnerModelsResponse } from "@/api-client";
import { concreteClaudeModelId, displayModelName } from "@/lib/hostedLLMModels";
import {
  parseSelectableLLMModelKey,
  selectableLLMModelLabelFromKey,
  selectableThinkingLevels,
} from "@/lib/selectableLLMModels";
import { draftStartThinkingPayload, THINKING_LEVELS, visibleThinkingLevelLabel } from "@/lib/thinkingLevel";

export const DRAFT_START_MODEL_AUTO = "auto";
const DRAFT_START_THINKING_DEFAULT = "default";
const LEGACY_DRAFT_THINKING_LEVELS = THINKING_LEVELS.slice(1).map(({ value }) => value);

export type DraftStartSelection = { model?: string; thinkingLevel?: string };
type DraftStartThinkingCatalog = Pick<
  FactoriesListFactoryLineRunnerModelsResponse,
  "thinkingByModel" | "defaultThinking"
>;

function hasDraftStartOverrides(selection: DraftStartSelection): boolean {
  return selection.model !== undefined || selection.thinkingLevel !== undefined;
}

type DraftStartModelOption = { value: string; label: string };

export function draftStartModelOptions(models: Array<{ id?: string; name?: string }> = []): DraftStartModelOption[] {
  const options = models
    .filter((item) => Boolean(item.id))
    .map((item) => ({
      value: item.id ?? "",
      label: selectableLLMModelLabelFromKey(item.name || item.id || ""),
      ...parseSelectableLLMModelKey(item.id ?? ""),
    }));
  const labelCounts = new Map<string, number>();
  const valuesByLabelAndSource = new Map<string, Map<string, Set<string>>>();
  for (const option of options) {
    labelCounts.set(option.label, (labelCounts.get(option.label) ?? 0) + 1);
    const sources = valuesByLabelAndSource.get(option.label) ?? new Map<string, Set<string>>();
    const values = sources.get(option.source) ?? new Set<string>();
    values.add(option.value);
    sources.set(option.source, values);
    valuesByLabelAndSource.set(option.label, sources);
  }
  return options.map((option) => {
    if (labelCounts.get(option.label) === 1) return { value: option.value, label: option.label };
    const source = connectionLabel(option.source) || "Line runner";
    const needsProvider =
      option.provider && (valuesByLabelAndSource.get(option.label)?.get(option.source)?.size ?? 0) > 1;
    const qualifier = needsProvider ? `${source} · ${connectionLabel(option.provider)}` : source;
    return { value: option.value, label: `${option.label} (${qualifier})` };
  });
}

function connectionLabel(id: string): string {
  const labels: Record<string, string> = {
    hosted: "Hosted",
    byok: "API key",
    subscription: "Subscription",
    openrouter: "OpenRouter",
    openai: "OpenAI",
    anthropic: "Anthropic",
  };
  return labels[id] ?? id;
}

function draftStartDefaultLabel(value?: string): string {
  return value && value !== "Default" ? `Default (${value})` : "Default";
}

export function draftStartDefaultModelLabel(
  defaults: DraftStartSelection | undefined,
  options: DraftStartModelOption[] = [],
) {
  const label = defaults && draftStartModelLabels(defaults.model ?? DRAFT_START_MODEL_AUTO, options);
  return draftStartDefaultLabel(label);
}

export function draftStartThinkingOptions(
  model: string | undefined,
  savedThinking: string | undefined,
  catalog?: DraftStartThinkingCatalog,
) {
  const levels = draftStartThinkingLevels(model, catalog);
  const inherit = supportsDraftStartThinking(savedThinking, levels);
  return [
    {
      value: inherit ? "" : DRAFT_START_THINKING_DEFAULT,
      label: inherit ? draftStartDefaultLabel(draftStartThinkingLabel(savedThinking)) : "Default",
    },
    ...(levels ?? LEGACY_DRAFT_THINKING_LEVELS).map((value) => ({
      value,
      label: visibleThinkingLevelLabel(value) ?? value,
    })),
  ];
}

export function selectDraftStartModel(
  selection: DraftStartSelection,
  savedThinking: string | undefined,
  catalog?: DraftStartThinkingCatalog,
): DraftStartSelection {
  const levels = draftStartThinkingLevels(selection.model, catalog);
  if (selection.thinkingLevel !== undefined && supportsDraftStartThinking(selection.thinkingLevel, levels)) {
    return selection;
  }
  return {
    model: selection.model,
    thinkingLevel: supportsDraftStartThinking(savedThinking, levels) ? undefined : DRAFT_START_THINKING_DEFAULT,
  };
}

function draftStartThinkingLevels(
  model: string | undefined,
  catalog?: DraftStartThinkingCatalog,
): string[] | undefined {
  const explicitModel = draftStartModelPayload(model);
  const thinking = explicitModel ? catalog?.thinkingByModel?.[explicitModel] : catalog?.defaultThinking;
  const hasReportedThinking = Boolean(catalog?.defaultThinking || Object.keys(catalog?.thinkingByModel ?? {}).length);
  return selectableThinkingLevels(thinking) ?? (hasReportedThinking ? LEGACY_DRAFT_THINKING_LEVELS : undefined);
}

function supportsDraftStartThinking(value: string | undefined, levels: string[] | undefined): boolean {
  const level = draftStartThinkingPayload(value ?? "");
  return !levels || !level || level === DRAFT_START_THINKING_DEFAULT || levels.includes(level);
}

function draftStartThinkingLabel(value: string | undefined): string {
  return visibleThinkingLevelLabel(value) ?? (value === "auto" ? "Auto" : "Default");
}

export function resolveDraftStartSelection(
  selection: DraftStartSelection,
  defaults: DraftStartSelection,
  options: DraftStartModelOption[] = [],
  defaultsStatus?: string,
) {
  const model = selection.model ?? defaults.model ?? "auto";
  const thinking = selection.thinkingLevel ?? defaults.thinkingLevel;
  const unresolvedModelStatus = selection.model === undefined ? defaultsStatus : undefined;
  const unresolvedThinkingStatus = selection.thinkingLevel === undefined ? defaultsStatus : undefined;
  const name = draftStartModelLabels(model, options, unresolvedModelStatus);
  const thinkingLabel = unresolvedThinkingStatus ?? draftStartThinkingLabel(thinking);
  const modelSource = selection.model === undefined ? " (Default)" : "";
  const thinkingSource = selection.thinkingLevel === undefined && thinkingLabel !== "Default" ? " (Default)" : "";
  const hasOnlyUnresolvedDefaults = Boolean(unresolvedModelStatus && unresolvedThinkingStatus);
  return {
    hasOnlyUnresolvedDefaults,
    hasOverrides: hasDraftStartOverrides(selection),
    isThinkingUnresolved: Boolean(unresolvedThinkingStatus),
    modelLabel: name,
    thinkingLabel,
    label: hasOnlyUnresolvedDefaults ? defaultsStatus : `${name}${modelSource} · ${thinkingLabel}${thinkingSource}`,
    accessibleLabel: hasOnlyUnresolvedDefaults
      ? defaultsStatus
      : `Model: ${name}${modelSource} · Thinking: ${thinkingLabel}${thinkingSource}`,
  };
}

function draftStartModelLabels(model: string, options: DraftStartModelOption[], unresolvedStatus?: string) {
  if (unresolvedStatus) return unresolvedStatus;
  if (model === "auto" || !model) return "Auto";
  return options.find((item) => item.value === model)?.label || selectableLLMModelLabelFromKey(model);
}

export function draftStartModelPayload(selected?: string): string | undefined {
  const trimmed = selected?.trim() ?? "";
  if (trimmed === "" || trimmed === DRAFT_START_MODEL_AUTO) {
    return undefined;
  }
  return trimmed;
}

/** Short label for a stored runner model id. Aliases use a versioned id from modelIds. */
export function displayRunnerModel(id: string, modelIds: readonly string[] = []): string {
  const trimmed = id.trim();
  if (trimmed === "") {
    return "";
  }
  if (trimmed.includes(" · ")) {
    return joinRunnerModels(trimmed.split(" · ").map((part) => displayRunnerModel(part, modelIds)));
  }
  return displayModelName(concreteClaudeModelId(trimmed, modelIds));
}

export function joinRunnerModels(ids: Array<string | undefined>): string {
  const unique = [...new Set(ids.map((id) => id?.trim() ?? "").filter(Boolean))];
  return unique.join(" · ");
}

type RunnerCanvasNode = {
  id?: string;
  component?: string;
  configuration?: { model?: unknown } | Record<string, unknown>;
};

const RUNNER_PROVIDER: Record<string, string> = {
  runnerClaudeCode: "anthropic",
  runnerCodex: "openai",
  runnerOpenRouter: "openrouter",
  runnerSuperPlane: "hosted",
};

export function runnerModelsFromCanvasNodes(nodes?: RunnerCanvasNode[]): string {
  return joinRunnerModels((nodes ?? []).map(runnerModelFromCanvasNode));
}

function runnerModelFromCanvasNode(node: RunnerCanvasNode): string | undefined {
  const model = node.configuration && "model" in node.configuration ? node.configuration.model : undefined;
  return typeof model === "string" ? model : undefined;
}

export function canvasNodesForRunnerModel(
  nodes?: RunnerCanvasNode[],
  statuses?: Record<string, string>,
): RunnerCanvasNode[] | undefined {
  if (!nodes || !statuses) {
    return nodes;
  }
  const ran = nodes.filter((node) => {
    const status = node.id ? statuses[node.id] : undefined;
    return Boolean(status && status !== "did_not_run");
  });
  if (ran.some((node) => runnerModelFromCanvasNode(node)?.trim())) {
    return ran;
  }
  return nodes;
}

function runnerAcceptsStartModel(component: string | undefined, model: string): boolean {
  const trimmed = model.trim();
  if (!trimmed) {
    return false;
  }
  const runner = RUNNER_PROVIDER[component ?? ""];
  if (!runner) {
    return false;
  }
  if (runner === "hosted" || runner === "openrouter") {
    return true;
  }
  const hint = startModelProvider(trimmed);
  return hint == null || hint === runner;
}

export function phaseWithRunnerModel<T extends { model?: string }>(phase: T, nodes?: RunnerCanvasNode[]): T {
  const start = phase.model?.trim();
  const fromCanvas = runnerModelsFromCanvasNodes(nodes);
  if (start && canvasRunnersAcceptStartModel(nodes, start)) {
    return phase;
  }
  if (fromCanvas) {
    return { ...phase, model: fromCanvas };
  }
  if (start) {
    return { ...phase, model: undefined };
  }
  return phase;
}

function canvasRunnersAcceptStartModel(nodes: RunnerCanvasNode[] | undefined, model: string): boolean {
  const runners = (nodes ?? []).filter((node) => RUNNER_PROVIDER[node.component ?? ""]);
  if (runners.length === 0) {
    return true;
  }
  return runners.some((node) => runnerAcceptsStartModel(node.component, model));
}

function startModelProvider(model: string): string | undefined {
  const id = model.toLowerCase();
  if (id.startsWith("anthropic/") || id.includes("claude")) {
    return "anthropic";
  }
  if (id.startsWith("openai/") || id.includes("codex") || /(^|\/)gpt-/.test(id) || /(^|\/)o[1-9]/.test(id)) {
    return "openai";
  }
  if (id.includes("/")) {
    return "openrouter";
  }
  return undefined;
}
