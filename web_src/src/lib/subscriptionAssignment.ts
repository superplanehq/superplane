import type { FactoriesFactoryOnboarding, FactoriesListFactoryOwnerEligibilityResponse } from "@/api-client";

export function usesSubscriptionRoundRobin(onboarding: FactoriesFactoryOnboarding | undefined): boolean {
  return onboarding?.codexSubscription === true && onboarding.codexAssignmentMode === "round_robin";
}

export type SubscriptionProvider = "codex" | "claude" | "cursor";

export function configuredWorkspaceSubscription(
  onboarding?: FactoriesFactoryOnboarding,
): SubscriptionProvider | undefined {
  return onboarding?.codexSubscription ? workspaceSubscriptionProvider(onboarding) : undefined;
}

export function workspaceSubscriptionProvider(
  onboarding: FactoriesFactoryOnboarding | undefined,
): SubscriptionProvider {
  if (onboarding?.subscriptionProvider === "cursor") return "cursor";
  return onboarding?.subscriptionProvider === "claude" ? "claude" : "codex";
}

export const subscriptionName = { codex: "ChatGPT", claude: "Claude", cursor: "Grok Build" } as const;
export const subscriptionAgent = { codex: "Codex", claude: "Claude", cursor: "Grok Build" } as const;

export const MODEL_SOURCE_UNAVAILABLE = "Select another model source in workspace settings to run tasks.";

export function confirmedEligibleOwner(
  result: { isSuccess: boolean; data?: FactoriesListFactoryOwnerEligibilityResponse },
  userId?: string,
) {
  if (!userId || !result.isSuccess) return undefined;
  return result.data?.members?.some((member) => member.userId === userId && member.eligible === true)
    ? userId
    : undefined;
}
