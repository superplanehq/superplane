import {
  hasHostedDefaultModel,
  newestClaudeModelInFamily,
  pickHostedModel,
  pickNewestModelMatching,
} from "@/lib/hostedLLMModels";
import { formatUsdCents } from "@/pages/factories/lib/workOrderUsage";

import type { SubscriptionProvider } from "@/lib/subscriptionAssignment";
import type { IntegrationId } from "./onboardingFixtures";

export const AGENT_PROVIDER_IDS = ["claude", "openai", "openrouter", "customLlm"] as const;

export type AgentProviderId = (typeof AGENT_PROVIDER_IDS)[number];

export type HostedLLMProviderId = "anthropic" | "openai" | "openrouter";

export type OnboardingAgentHarness =
  | "AGENT_HARNESS_CURSOR"
  | "AGENT_HARNESS_CLAUDE_CODE"
  | "AGENT_HARNESS_CODEX"
  | "AGENT_HARNESS_SUPERPLANE";

export type OnboardingAgentPlan = {
  providerId?: AgentProviderId;
  defaultOwnerId?: string;
  component: "runnerCursor" | "runnerClaudeCode" | "runnerCodex" | "runnerOpenRouter" | "runnerSuperPlane";
  credentialsSource: "integration" | "hosted" | "subscription";
  integrationName?: AgentProviderId;
  harness: OnboardingAgentHarness;
  model: string;
  /** Model for agents that weigh evidence rather than write code, such as planning. */
  planningModel: string;
  /** Set when the agent runs OpenCode against a custom provider. */
  llmProvider?: "custom";
};

export type HostedModelsByProvider = Record<HostedLLMProviderId, string[]>;

type AgentProviderSpec = {
  component: OnboardingAgentPlan["component"];
  hostedProvider: HostedLLMProviderId;
  harness: OnboardingAgentHarness;
  defaultModel: string;
  /** Default for planning-style agents when no allowlist is available. */
  defaultPlanningModel: string;
  /** Substring that finds the planning model on an allowlist. */
  planningModelHint: string;
  /** Claude family whose newest model on the key runs implementation. */
  modelFamily?: string;
  /** Claude family whose newest model on the key runs planning. */
  planningModelFamily?: string;
};

const AGENT_PROVIDER_SPECS: Record<AgentProviderId, AgentProviderSpec> = {
  claude: {
    component: "runnerClaudeCode",
    hostedProvider: "anthropic",
    harness: "AGENT_HARNESS_CLAUDE_CODE",
    defaultModel: "claude-sonnet-4-6",
    defaultPlanningModel: "claude-opus-5-5",
    planningModelHint: "opus",
    modelFamily: "sonnet",
    planningModelFamily: "opus",
  },
  openai: {
    component: "runnerCodex",
    hostedProvider: "openai",
    harness: "AGENT_HARNESS_CODEX",
    defaultModel: "gpt-5",
    defaultPlanningModel: "gpt-5",
    planningModelHint: "gpt-5",
  },
  openrouter: {
    component: "runnerOpenRouter",
    hostedProvider: "openrouter",
    harness: "AGENT_HARNESS_CLAUDE_CODE",
    defaultModel: "anthropic/claude-sonnet-4-6",
    defaultPlanningModel: "anthropic/claude-opus-5-5",
    planningModelHint: "opus",
  },
  customLlm: {
    component: "runnerOpenRouter",
    hostedProvider: "openrouter",
    harness: "AGENT_HARNESS_CLAUDE_CODE",
    defaultModel: "",
    defaultPlanningModel: "",
    planningModelHint: "",
  },
};

// A hosted run only accepts a model id from the allowlist, so the planning
// model has to come from the same list as the standard model. An empty list
// uses a versioned model id.
function planningModelFor(spec: AgentProviderSpec, modelIds: string[], model: string): string {
  if (modelIds.length === 0) return spec.defaultPlanningModel;
  if (spec.planningModelFamily) {
    return newestClaudeModelInFamily(modelIds, spec.planningModelFamily) ?? model;
  }
  return pickNewestModelMatching(modelIds, spec.planningModelHint) ?? model;
}

function implementationModelFor(spec: AgentProviderSpec, modelIds: string[]): string {
  const newest = spec.modelFamily ? newestClaudeModelInFamily(modelIds, spec.modelFamily) : undefined;
  return newest ?? pickHostedModel(spec.hostedProvider, modelIds) ?? spec.defaultModel;
}

export function isAgentProviderConnected(connected: Set<IntegrationId>): boolean {
  return AGENT_PROVIDER_IDS.some((id) => connected.has(id));
}

export function isAgentStepReady(connected: Set<IntegrationId>, remainingCreditCents: number): boolean {
  return remainingCreditCents > 0 || isAgentProviderConnected(connected);
}

export function resolveOnboardingAgent(args: {
  connected: Set<IntegrationId>;
  hostedModels: HostedModelsByProvider;
  /** Model ids returned by a connected custom provider. */
  customModels?: string[];
  defaultHostedProvider?: string;
  defaultHostedModel?: string;
  /** Require a connected provider key instead of falling back to hosted models. */
  preferOwnKey?: boolean;
  subscription?: { ready: boolean; provider?: SubscriptionProvider; defaultOwnerId?: string };
}): OnboardingAgentPlan | undefined {
  if (args.subscription) {
    if (!args.subscription.ready) return undefined;
    return subscriptionPlan(args.subscription.provider ?? "codex", args.subscription.defaultOwnerId);
  }
  if (args.preferOwnKey) {
    return connectedProviderPlan(args);
  }

  const hosted = hostedSuperPlanePlan(args);
  if (hosted) return hosted;

  return connectedProviderPlan(args);
}

function connectedProviderPlan(args: {
  connected: Set<IntegrationId>;
  hostedModels: HostedModelsByProvider;
  customModels?: string[];
}): OnboardingAgentPlan | undefined {
  for (const providerId of AGENT_PROVIDER_IDS) {
    if (!args.connected.has(providerId)) continue;
    const plan = planForConnectedProvider(providerId, args.hostedModels, args.customModels ?? []);
    if (plan) return plan;
  }
  return undefined;
}

function hostedSuperPlanePlan(args: {
  defaultHostedProvider?: string;
  defaultHostedModel?: string;
}): OnboardingAgentPlan | undefined {
  if (!hasHostedDefaultModel(args)) return undefined;

  return {
    component: "runnerSuperPlane",
    credentialsSource: "hosted",
    harness: "AGENT_HARNESS_SUPERPLANE",
    model: "",
    planningModel: "",
  };
}

/**
 * A hosted default can run the agent without a provider key. Billing controls
 * hosted runs after setup. Installations without a hosted default still use
 * the connection step.
 */
export function isHostedAgentReady(plan: OnboardingAgentPlan | undefined): boolean {
  return plan?.component === "runnerSuperPlane";
}

/** "subscription" is a ChatGPT subscription for Codex. It keeps its older name. */
export type OnboardingAgentCredentialChoice =
  | "own-key"
  | "hosted"
  | "subscription"
  | "claude-subscription"
  | "cursor-subscription";

export function subscriptionProviderForChoice(
  choice: OnboardingAgentCredentialChoice | null | undefined,
): SubscriptionProvider | undefined {
  if (choice === "cursor-subscription") return "cursor";
  if (choice === "subscription") return "codex";
  if (choice === "claude-subscription") return "claude";
  return undefined;
}

/** Subscription runs resolve the default model from the task owner's catalog. */
function subscriptionPlan(provider: SubscriptionProvider, defaultOwnerId?: string): OnboardingAgentPlan | undefined {
  if (provider === "cursor") {
    if (!defaultOwnerId) return undefined;
    return {
      component: "runnerCursor",
      credentialsSource: "subscription",
      harness: "AGENT_HARNESS_CURSOR",
      defaultOwnerId,
      model: "",
      planningModel: "",
    };
  }
  const agent = AGENT_PROVIDER_SPECS[provider === "claude" ? "claude" : "openai"];
  return {
    component: agent.component,
    credentialsSource: "subscription",
    harness: agent.harness,
    model: "",
    planningModel: "",
  };
}

/**
 * A model source choice must be made before setup finishes. Own-key setup
 * finishes only after a provider key is connected.
 */
export function agentFinishReady(args: {
  modelSourceChoice: boolean;
  credentialChoice: OnboardingAgentCredentialChoice | null;
  providerConnected: boolean;
  agentReady: boolean;
  hostedAgentReady: boolean;
  subscriptionReady?: boolean;
  claudeSubscriptionReady?: boolean;
  cursorSubscriptionReady?: boolean;
}): boolean {
  if (args.modelSourceChoice && !args.credentialChoice) return false;
  if (args.credentialChoice === "subscription") return args.subscriptionReady === true;
  if (args.credentialChoice === "cursor-subscription") return args.cursorSubscriptionReady === true;
  if (args.credentialChoice === "claude-subscription") return args.claudeSubscriptionReady === true;
  if (args.credentialChoice === "own-key") return args.providerConnected;
  return args.agentReady || args.hostedAgentReady;
}

export function firstWorkOrderAgentError(args: {
  remainingCreditCents: number;
  hostedModelsLoading: boolean;
  plan: OnboardingAgentPlan | undefined;
}): string | null {
  if (args.plan?.component === "runnerSuperPlane") return null;
  if (args.hostedModelsLoading) {
    return "Hosted models are still loading. Try again.";
  }
  if (args.plan) return null;
  if (args.remainingCreditCents <= 0) {
    return "Connect Anthropic, OpenAI, or OpenRouter, or use hosted credit.";
  }
  return "Ask an installation admin to set a SuperPlane agent model.";
}

export function shouldShowHostedCreditGrant(grantTotalCents: number, billingEnabled: boolean): boolean {
  return billingEnabled && grantTotalCents > 0;
}

export function hostedCreditGrantCopy(remainingCreditCents: number): string {
  if (remainingCreditCents > 0) {
    return `This organization has ${formatUsdCents(remainingCreditCents)} of trial usage for machines and managed models. Contact an installation admin to keep hosted runs after the trial.`;
  }
  return "Trial credit is used up. Contact an installation admin or connect a provider to continue.";
}

function planForConnectedProvider(
  providerId: AgentProviderId,
  hostedModels: HostedModelsByProvider,
  customModels: string[],
): OnboardingAgentPlan | undefined {
  if (providerId === "customLlm") {
    const model = [...customModels]
      .map((id) => id.trim())
      .filter(Boolean)
      .sort()[0];
    if (!model) return undefined;
    return {
      providerId,
      component: "runnerOpenRouter",
      credentialsSource: "integration",
      integrationName: providerId,
      harness: "AGENT_HARNESS_CLAUDE_CODE",
      model,
      planningModel: model,
      llmProvider: "custom",
    };
  }
  const spec = AGENT_PROVIDER_SPECS[providerId];
  const modelIds = hostedModels[spec.hostedProvider];
  const model = implementationModelFor(spec, modelIds);
  return {
    providerId,
    component: spec.component,
    credentialsSource: "integration",
    integrationName: providerId,
    harness: spec.harness,
    model,
    planningModel: planningModelFor(spec, modelIds, model),
  };
}
