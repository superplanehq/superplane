import type { FactoriesFactoryOnboarding } from "@/api-client";

export function usesSubscriptionRoundRobin(onboarding: FactoriesFactoryOnboarding | undefined): boolean {
  return onboarding?.codexSubscription === true && onboarding.codexAssignmentMode === "round_robin";
}

export type SubscriptionProvider = "codex" | "claude";

export function workspaceSubscriptionProvider(
  onboarding: FactoriesFactoryOnboarding | undefined,
): SubscriptionProvider {
  return onboarding?.subscriptionProvider === "claude" ? "claude" : "codex";
}

export const subscriptionName = { codex: "ChatGPT", claude: "Claude" } as const;
export const subscriptionAgent = { codex: "Codex", claude: "Claude" } as const;

export const MODEL_SOURCE_UNAVAILABLE = "Select another model source in workspace settings to run tasks.";
