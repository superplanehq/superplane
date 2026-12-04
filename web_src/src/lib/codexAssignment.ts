import type { FactoriesFactoryOnboarding } from "@/api-client";

export function usesCodexRoundRobin(onboarding: FactoriesFactoryOnboarding | undefined): boolean {
  return onboarding?.codexSubscription === true && onboarding.codexAssignmentMode === "round_robin";
}
