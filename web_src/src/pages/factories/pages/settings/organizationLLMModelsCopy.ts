const BYOK_PROVIDER_PRODUCT_NAMES: Record<string, string> = {
  anthropic: "Claude",
  openai: "OpenAI",
  openrouter: "OpenRouter",
  custom: "Custom provider",
  bedrock: "Amazon Bedrock",
};

export const CUSTOM_LLM_API_TYPES = [
  { id: "anthropic", label: "Anthropic" },
  { id: "openai", label: "OpenAI" },
  { id: "openai-compatible", label: "OpenAI-compatible" },
] as const;

export function byokProviderProductName(provider: string): string {
  return BYOK_PROVIDER_PRODUCT_NAMES[provider] ?? provider;
}

export function providerKeyHeading(provider: string): string {
  if (provider === "custom") {
    return "Your custom provider";
  }
  return `Your ${byokProviderProductName(provider)} key`;
}

export function providerKeyIntegrationLink(provider: string): string {
  if (provider === "custom") {
    return "Open integration";
  }
  return `Open ${byokProviderProductName(provider)} integration`;
}

export const ORGANIZATION_LLM_MODELS_COPY = {
  pageTitle: "Models",
  pageSubtitle: "Select the models that agents in this workspace can use.",
  modelsTitle: "Models",
  hostedModelsEmpty: "No SuperPlane-hosted models are available.",
  ownKeyHelper: "Agents in this workspace run with this key. Your provider bills these runs.",
  hostedBadge: "SuperPlane",
  ownKeyBadge: "Your key",
  subscriptionBadge: "ChatGPT",
  subscriptionTitle: "ChatGPT subscription",
  subscriptionHelper:
    "Choose native models for this workspace. Each task owner uses their personal ChatGPT subscription.",
  subscriptionLoading: "Loading models from the ChatGPT subscription...",
  subscriptionEmptyCatalog: "Unable to list models from the ChatGPT subscription.",
  subscriptionReconnect: "Connect your Codex account again to load subscription models.",
  noProviderTitle: "Connect a model provider",
  noProviderDescription: "Connect Claude, OpenAI, or OpenRouter on Integrations. All models from the key are enabled.",
  noProviderAction: "Open Integrations",
  loading: "Loading models...",
  listError: "Unable to list models from the connected key.",
  emptyCatalog: "No models are available from the connected key.",
  save: "Save models",
  saving: "Saving...",
  saveSuccess: "Models saved.",
  saveError: "Unable to save models.",
  noPermission: "You do not have permission to update workspace models.",
} as const;

export function modelSourceSwitchLabel(source: string): string {
  if (source === "unavailable") return "current source";
  if (source === "subscription") return "Codex subscription";
  if (source === "cursor-subscription") return "Grok Build subscription";
  if (source === "claude-subscription") return "Claude subscription";
  return source === "hosted" ? "SuperPlane" : byokProviderProductName(source);
}
