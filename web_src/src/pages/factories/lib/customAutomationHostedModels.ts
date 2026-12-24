import type { CanvasesCanvas } from "@/api-client";
import { HOSTED_LLM_PROVIDERS, parseHostedLLMModelKey } from "@/lib/hostedLLMModels";
import {
  SELECTABLE_LLM_SOURCE_BYOK,
  SELECTABLE_LLM_SOURCE_HOSTED,
  SELECTABLE_LLM_SOURCE_SUBSCRIPTION,
  type SelectableLLMModel,
} from "@/lib/selectableLLMModels";

export type AutomationHostedModels = {
  models: SelectableLLMModel[];
  savedKey?: string;
};

const namespaces = new Set<string>([
  ...HOSTED_LLM_PROVIDERS,
  SELECTABLE_LLM_SOURCE_HOSTED,
  SELECTABLE_LLM_SOURCE_BYOK,
  SELECTABLE_LLM_SOURCE_SUBSCRIPTION,
]);

function qualifiedModel(value: string): string {
  const compact = value.trim().replace(/^(hosted|byok|subscription)\s*::/i, "");
  const { provider, model } = parseHostedLLMModelKey(compact);
  if (!namespaces.has(provider.trim().toLowerCase()) || !model) return value.trim();
  return `${provider.trim().toLowerCase()}::${model.trim()}`;
}

function selectedModel(value: string, models: SelectableLLMModel[]): SelectableLLMModel | undefined {
  const qualified = qualifiedModel(value);
  const exact = models.find(({ key }) => qualifiedModel(key) === qualified);
  if (exact) return exact;
  const matches = models.filter(({ portableId, model }) => portableId === value || model.id === value);
  const identities = new Set(matches.map(({ portableId, model }) => portableId ?? model.id));
  return identities.size === 1 ? matches[0] : undefined;
}

export function hostedModelForPicker(value: string | undefined, hosted?: AutomationHostedModels): string | undefined {
  if (!value || !hosted) return value;
  const selected = selectedModel(value.trim(), hosted.models);
  if (!selected) return value;
  const saved = selectedModel(hosted.savedKey ?? "", hosted.models);
  const route =
    saved && (saved.portableId ?? saved.model.id) === (selected.portableId ?? selected.model.id) ? saved : selected;
  return route.source.id === SELECTABLE_LLM_SOURCE_HOSTED ? route.key : route.model.id;
}

export function hostedModelForYaml(value: unknown, hosted?: AutomationHostedModels): string | undefined {
  if (typeof value !== "string" || !value.trim()) return undefined;
  const id = value.trim();
  const selected = hosted && selectedModel(id, hosted.models);
  if (selected?.portableId) return selected.portableId;
  // The server normalizes unavailable legacy IDs with the same catalog resolver.
  const qualified = qualifiedModel(id);
  const parsed = parseHostedLLMModelKey(qualified);
  return namespaces.has(parsed.provider.trim().toLowerCase()) && parsed.model ? parsed.model : qualified;
}

export function automationModelForYaml(
  value: unknown,
  component?: string,
  hosted?: AutomationHostedModels,
  harness?: string,
) {
  // Keep the provider's native ID even while the editor resolves the workspace agent.
  if (component === "runnerCursor" || harness === "cursor") return typeof value === "string" ? value : undefined;
  return hostedModelForYaml(value, hosted);
}

export function updateRequestedAutomationModel(
  previous: Record<string, unknown> | undefined,
  next: Record<string, unknown>,
  canvas?: CanvasesCanvas,
  component?: string,
): Record<string, unknown> {
  if (next.model === previous?.model) return next;
  // Raw Canvas agents keep their provider-native configuration contract.
  if (!Object.prototype.hasOwnProperty.call(previous ?? {}, "requestedModel") && !hasFactoryAutomationTemplate(canvas))
    return next;
  return { ...next, requestedModel: automationModelForYaml(next.model, component) ?? "" };
}

function hasFactoryAutomationTemplate(canvas: CanvasesCanvas | undefined): boolean {
  return (canvas?.spec?.nodes ?? []).some(({ metadata }) => {
    const template = metadata?.factoryTemplate;
    return (
      typeof template === "object" &&
      template !== null &&
      "id" in template &&
      typeof template.id === "string" &&
      template.id !== ""
    );
  });
}
