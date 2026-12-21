import type { OrganizationsSelectableLlmModel, OrganizationsSelectableLlmThinking } from "@/api-client";
import { compareModelLabels, hostedLLMTechnicalName, parseHostedLLMModelKey, specificModelId } from "./hostedLLMModels";

export const SELECTABLE_LLM_SOURCE_HOSTED = "hosted";
export const SELECTABLE_LLM_SOURCE_BYOK = "byok";
export const SELECTABLE_LLM_SOURCE_SUBSCRIPTION = "subscription";

const cursorSettings = "Settings → Subscriptions → Grok Build";

export function cursorCatalogMessage(status: string | undefined, ownerOnly = false, owner = "task owner"): string {
  switch (status) {
    case "owner_refresh_required":
    case "refresh_required":
      return ownerOnly || status === "owner_refresh_required"
        ? `Only the ${owner} can refresh these models. Ask them to select Refresh models in ${cursorSettings}.`
        : `Select Refresh models in ${cursorSettings}.`;
    case "refreshing":
      return "Grok Build is updating the model list. Try again shortly.";
    case "retry_later":
      return ownerOnly
        ? `Grok Build could not update the model list. Ask the ${owner} to refresh it again later.`
        : `Grok Build could not update the model list. Try Refresh models again later in ${cursorSettings}.`;
    case "unavailable":
      return ownerOnly
        ? `Ask the ${owner} to connect their account in ${cursorSettings}.`
        : `Connect your account in ${cursorSettings}.`;
    default:
      return `No Grok Build models are available. Check the workspace model policy or refresh models in ${cursorSettings}.`;
  }
}

export type SelectableLLMSourceID =
  | typeof SELECTABLE_LLM_SOURCE_HOSTED
  | typeof SELECTABLE_LLM_SOURCE_BYOK
  | typeof SELECTABLE_LLM_SOURCE_SUBSCRIPTION;

export type SelectableLLMNamedID = {
  id: string;
  name: string;
};

export type SelectableLLMModel = {
  source: SelectableLLMNamedID;
  provider: SelectableLLMNamedID;
  model: SelectableLLMNamedID;
  key: string;
  label: string;
  portableId?: string;
  thinkingLevels?: string[];
  cursorVariants?: OrganizationsSelectableLlmModel["cursorVariants"];
};

export function cursorVariantSelection(variants: SelectableLLMModel["cursorVariants"], selected = "") {
  const reported = (variants ?? []).flatMap(({ id, name }) => (id ? [{ value: id, label: name || id }] : []));
  const fallback = variants?.find(({ isDefault }) => isDefault);
  const options = [{ value: "", label: fallback?.name ? `Default (${fallback.name})` : "Default" }, ...reported];
  const match = options.find(({ value }) => value === selected);
  return {
    value: selected,
    label: match?.label ?? "Unavailable variant",
    unavailable: !match,
    visible: reported.length > 0,
    options,
  };
}

export function selectableLLMModelKey(source: string, provider: string, model: string): string {
  const trimmedSource = source.trim();
  const trimmedProvider = provider.trim();
  const trimmedModel = model.trim();
  if (trimmedSource === "" || trimmedProvider === "" || trimmedModel === "") {
    return "";
  }
  return `${trimmedSource}::${trimmedProvider}::${trimmedModel}`;
}

export function parseSelectableLLMModelKey(value: string): {
  source: string;
  provider: string;
  model: string;
} {
  const parts = value.split("::");
  if (parts.length < 3) {
    return { source: "", provider: "", model: "" };
  }
  return { source: parts[0] ?? "", provider: parts[1] ?? "", model: parts.slice(2).join("::") };
}

export function selectableLLMModelLabel(provider: string, model: string): string {
  return hostedLLMTechnicalName(provider, model);
}

export function selectableLLMModelLabelFromKey(value: string): string {
  const parsed = parseSelectableLLMModelKey(value);
  if (parsed.provider === "") {
    return value.trim();
  }
  return selectableLLMModelLabel(parsed.provider, parsed.model);
}

export function sortSelectableLLMModels(models: SelectableLLMModel[]): SelectableLLMModel[] {
  return models.slice().sort((left, right) => {
    const byLabel = compareModelLabels(left.label, right.label);
    if (byLabel !== 0) {
      return byLabel;
    }
    if (left.source.id !== right.source.id) {
      return left.source.id.localeCompare(right.source.id);
    }
    return left.key.localeCompare(right.key);
  });
}

export function selectableLLMModelsForProvider(models: SelectableLLMModel[], provider: string): SelectableLLMModel[] {
  const wanted = provider.trim();
  if (wanted === "") {
    return [];
  }
  return models.filter((model) => model.provider.id === wanted);
}

const LEGACY_CLAUDE_MODEL_ALIASES = new Set(["haiku", "opus", "sonnet"]);

function modelLeaf(id: string): string {
  const trimmed = id.trim().toLowerCase();
  const slash = trimmed.lastIndexOf("/");
  return slash >= 0 ? trimmed.slice(slash + 1) : trimmed;
}

/** Permitted model that replaces an empty value or a Claude alias. */
export function defaultByokRunnerModel(current: string, provider: string, modelIds: string[]): string | undefined {
  const selected = current.trim();
  const usesClaudeAliases = provider === "anthropic" || provider === "openrouter";
  if (modelIds.includes(selected)) {
    return undefined;
  }
  if (selected !== "") {
    return usesClaudeAliases ? specificModelId(selected, modelIds) : undefined;
  }
  return modelIds.filter((id) => !usesClaudeAliases || !LEGACY_CLAUDE_MODEL_ALIASES.has(modelLeaf(id))).sort()[0];
}

export function byokRunnerModelOptions(models: SelectableLLMModel[]): Array<{ value: string; label: string }> {
  return models.map((model) => ({ value: model.model.id, label: model.label }));
}

export function selectableLLMModelsFromResponse(
  items: OrganizationsSelectableLlmModel[],
  sources?: SelectableLLMSourceID[],
): SelectableLLMModel[] {
  const listed = items.flatMap((item) => {
    const mapped = selectableLLMModelFromResponse(item);
    return mapped ? [mapped] : [];
  });
  const filtered = sources
    ? listed.filter((item) => sources.includes(item.source.id as SelectableLLMSourceID))
    : listed;
  return sortSelectableLLMModels(distinguishCursorModels(filtered));
}

function distinguishCursorModels(models: SelectableLLMModel[]): SelectableLLMModel[] {
  const counts = new Map<string, number>();
  for (const { model } of selectableLLMModelsForProvider(models, "cursor")) {
    counts.set(model.name, (counts.get(model.name) ?? 0) + 1);
  }
  if (!counts.size) return models;

  return models.map((entry) => {
    const { model, provider } = entry;
    if (provider.id !== "cursor" || counts.get(model.name) === 1) return entry;
    const name = `${model.name} (${model.id})`;
    return { ...entry, model: { ...model, name }, label: name };
  });
}

export function hostedSelectableLLMModelKey(provider: string, model: string): string {
  return selectableLLMModelKey(SELECTABLE_LLM_SOURCE_HOSTED, provider, model);
}

function selectableNamedID(value: { id?: string; name?: string } | undefined): SelectableLLMNamedID | undefined {
  const id = value?.id?.trim() ?? "";
  if (id === "") {
    return undefined;
  }
  return { id, name: value?.name?.trim() || id };
}

export function selectableThinkingLevels(thinking?: OrganizationsSelectableLlmThinking): string[] | undefined {
  return thinking && (thinking.supportedEffortLevels ?? []);
}

function selectableLLMModelFromResponse(item: OrganizationsSelectableLlmModel): SelectableLLMModel | undefined {
  const key = item.key?.trim() ?? "";
  const source = selectableNamedID(item.source);
  const provider = selectableNamedID(item.provider);
  const model = selectableNamedID(item.model);
  if (key === "" || !source || !provider || !model) {
    return undefined;
  }
  return {
    source,
    provider,
    model,
    key,
    label: item.label?.trim() || model.id,
    ...(item.portableId ? { portableId: item.portableId.trim() } : {}),
    ...(item.cursorVariants?.length ? { cursorVariants: item.cursorVariants } : {}),
    ...(item.thinking ? { thinkingLevels: selectableThinkingLevels(item.thinking) } : {}),
  };
}

export function resolveSelectableLLMModelKey(
  sessionKey: string,
  models: SelectableLLMModel[],
  instanceHostedKey = "",
): string {
  const session = sessionKey.trim();
  if (session !== "") {
    return session;
  }
  const instance = instanceHostedKey.trim();
  if (instance !== "" && models.some((model) => model.key === instance)) {
    return instance;
  }
  return "";
}

export function normalizeSuperPlaneModelValue(value: string): string {
  const trimmed = value.trim();
  if (trimmed === "") {
    return "";
  }
  const selectable = parseSelectableLLMModelKey(trimmed);
  if (selectable.source === SELECTABLE_LLM_SOURCE_HOSTED && selectable.provider !== "" && selectable.model !== "") {
    return selectableLLMModelKey(selectable.source, selectable.provider, selectable.model);
  }
  const hosted = parseHostedLLMModelKey(trimmed);
  if (hosted.provider === SELECTABLE_LLM_SOURCE_HOSTED || hosted.provider === SELECTABLE_LLM_SOURCE_BYOK) {
    return trimmed;
  }
  if (hosted.provider !== "" && hosted.model !== "") {
    return hostedSelectableLLMModelKey(hosted.provider, hosted.model);
  }
  return trimmed;
}
