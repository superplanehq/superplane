import { useProviderKeyModels } from "@/hooks/useLLMModelAllowlists";
import type { SubscriptionProvider } from "@/lib/subscriptionAssignment";
import { useOrganizationWorkspaceUsage } from "@/hooks/useOrganizationWorkspaceUsage";
import { hostedModelIds } from "@/lib/hostedLLMModels";
import { parseWorkOrderMetric } from "@/pages/factories/lib/workOrderUsage";
import type { FactoryAgentRewrite } from "@/pages/home/factories";
import type { IntegrationSelections } from "@/pages/home/InstallIntegrationsSection";

import {
  AGENT_PROVIDER_IDS,
  resolveOnboardingAgent,
  type AgentProviderId,
  type OnboardingAgentPlan,
} from "./onboardingAgentReadiness";
import type { IntegrationId } from "./onboardingFixtures";

type AgentChoices = {
  hostedAvailable?: boolean;
  preferOwnKey?: boolean;
  selectedModel?: string | null;
  subscription?: { ready: boolean; loading: boolean; provider?: SubscriptionProvider; defaultOwnerId?: string };
};

export function useOnboardingAgentPlan(
  organizationId: string,
  connected: Set<IntegrationId>,
  remainingCreditCents: number,
  choices: AgentChoices = {},
) {
  const queries = {
    claude: useProviderKeyModels(organizationId, "anthropic", connected.has("claude")),
    openai: useProviderKeyModels(organizationId, "openai", connected.has("openai")),
    openrouter: useProviderKeyModels(organizationId, "openrouter", connected.has("openrouter")),
    customLlm: useProviderKeyModels(organizationId, "custom", connected.has("customLlm")),
    bedrock: useProviderKeyModels(organizationId, "bedrock", connected.has("bedrock")),
  };
  const plan = resolveOnboardingAgent({
    connected,
    hostedModels: {
      anthropic: byokModelIds(queries.claude.data),
      openai: byokModelIds(queries.openai.data),
      openrouter: byokModelIds(queries.openrouter.data),
    },
    customModels: byokModelIds(queries.customLlm.data),
    bedrockModels: byokModelIds(queries.bedrock.data),
    hostedAvailable: choices.hostedAvailable,
    preferOwnKey: choices.preferOwnKey,
    subscription: choices.subscription,
  });
  const query = onboardingModelQuery(plan, connected, queries, choices.subscription);
  return {
    remainingCreditCents,
    hostedModelsLoading: choices.subscription?.loading ?? Boolean(query && !query.isFetched),
    ...onboardingModelChoice(plan, query, choices.selectedModel),
  };
}

function onboardingModelQuery(
  plan: OnboardingAgentPlan | undefined,
  connected: Set<IntegrationId>,
  queries: Record<AgentProviderId, ReturnType<typeof useProviderKeyModels>>,
  subscription: AgentChoices["subscription"],
) {
  if (subscription || plan?.credentialsSource === "subscription" || plan?.credentialsSource === "hosted") {
    return undefined;
  }

  const providerId = plan?.providerId ?? AGENT_PROVIDER_IDS.find((id) => connected.has(id));
  return providerId ? queries[providerId] : undefined;
}

function onboardingModelChoice(
  plan: OnboardingAgentPlan | undefined,
  query: ReturnType<typeof useProviderKeyModels> | undefined,
  selectedModel: string | null | undefined,
) {
  if (!query) return { plan, modelPicker: undefined };
  const models = agentUsableModelIds(byokModelIds(query.data));
  const defaultModel = plan && models.includes(plan.model) ? plan.model : (models[0] ?? "");
  const selectedIsUnusable = Boolean(selectedModel) && agentUsableModelIds([selectedModel ?? ""]).length === 0;
  const model = selectedIsUnusable ? defaultModel : (selectedModel ?? defaultModel);
  const ready = model !== "" && models.includes(model) && query.isFetched && !query.isError;
  return {
    modelPicker: {
      models,
      value: ready ? model : "",
      loading: !query.isFetched,
      error: query.isError,
      retry: () => {
        void query.refetch();
      },
    },
    plan: ready && plan ? { ...plan, model, planningModel: model } : undefined,
  };
}

const NON_AGENT_MODEL_SEGMENTS = new Set([
  "audio",
  "babbage",
  "dall",
  "davinci",
  "embedding",
  "embeddings",
  "image",
  "moderation",
  "moderations",
  "realtime",
  "sora",
  "transcribe",
  "transcription",
  "tts",
  "whisper",
]);

export function agentUsableModelIds(ids: string[]): string[] {
  return ids.filter((id) => {
    const segments = id
      .trim()
      .toLowerCase()
      .split(/[^a-z0-9]+/)
      .filter(Boolean);
    return segments.length > 0 && !segments.some((segment) => NON_AGENT_MODEL_SEGMENTS.has(segment));
  });
}

/** Keep organization selections within the models available to this key. */
export function byokModelIds(
  data: { selected?: { id?: string | null }[]; candidates?: { id?: string | null }[] } | undefined,
): string[] {
  const selected = hostedModelIds(data?.selected);
  const candidates = hostedModelIds(data?.candidates);
  return selected.length > 0 ? selected.filter((id) => candidates.includes(id)) : candidates;
}

export function agentRewriteFromPlan(
  plan: OnboardingAgentPlan,
  selections: IntegrationSelections,
): FactoryAgentRewrite {
  if (plan.component === "runnerSuperPlane") {
    return {
      component: "runnerSuperPlane",
      model: "",
      planningModel: "",
    };
  }
  if (plan.credentialsSource === "subscription") {
    return {
      component: plan.component,
      model: plan.model,
      planningModel: plan.planningModel,
      credentials: { source: "subscription" },
    };
  }
  const integrationName = plan.integrationName;
  if (!integrationName) {
    throw new Error("Agent integration is missing");
  }
  return {
    component: plan.component,
    model: plan.model,
    planningModel: plan.planningModel,
    credentials: {
      source: "integration",
      name: selections[integrationName]?.name ?? integrationName,
    },
    ...(plan.llmProvider ? { llmProvider: plan.llmProvider } : {}),
  };
}

export function useOnboardingAgentContext(
  organizationId: string,
  connected: Set<IntegrationId>,
  choices: AgentChoices,
) {
  const spend = useOrganizationWorkspaceUsage(organizationId);
  const remainingCreditCents = parseWorkOrderMetric(spend.data?.remainingCreditCents);
  return useOnboardingAgentPlan(organizationId, connected, remainingCreditCents, choices);
}
