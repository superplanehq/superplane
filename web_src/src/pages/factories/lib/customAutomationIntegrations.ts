import { integrationProviders } from "../../../../../pkg/components/runner/superplane_mcp/generated/providers";

export { integrationProviders };
type IntegrationProvider = (typeof integrationProviders)[number]["id"];
export type AutomationIntegrationBindings = Partial<Record<IntegrationProvider, { uses: string }>>;

function isIntegrationProvider(provider: string): provider is IntegrationProvider {
  return integrationProviders.some(({ id }) => id === provider);
}

export function parseIntegrationBindings(value: unknown): AutomationIntegrationBindings | undefined {
  if (value === undefined) return undefined;
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    throw new Error("integrations · Enter a mapping.");
  }
  const result: AutomationIntegrationBindings = {};
  for (const [provider, reference] of Object.entries(value)) {
    if (!isIntegrationProvider(provider)) {
      throw new Error(`integrations.${provider} · Select a supported integration provider.`);
    }
    if (!reference || typeof reference !== "object" || Array.isArray(reference)) {
      throw new Error(`integrations.${provider} · Enter a mapping with uses.`);
    }
    const fields = reference as Record<string, unknown>;
    if (Object.keys(fields).some((field) => field !== "uses")) {
      throw new Error(`integrations.${provider} · Use uses to reference an installed connection.`);
    }
    if (typeof fields.uses !== "string" || !fields.uses.trim() || /[\r\n]/.test(fields.uses)) {
      throw new Error(`integrations.${provider}.uses · Enter the integration instance name on one line.`);
    }
    result[provider] = { uses: fields.uses };
  }
  return result;
}
