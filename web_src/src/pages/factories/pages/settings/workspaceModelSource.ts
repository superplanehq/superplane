import type { FactoryOnboardingAgentHarness } from "@/api-client";

/** "subscription" is ChatGPT for Codex. "claude-subscription" is Claude for Claude Code. */
export type WorkspaceModelSource = "hosted" | "own-key" | "subscription" | "claude-subscription";

/**
 * Workspace setup saves the model source as the agent harness. Workspaces
 * without a saved harness use a connected key when one exists.
 */
export function workspaceModelSource(
  harness: FactoryOnboardingAgentHarness | undefined,
  anyProviderConnected: boolean,
  codexSubscription = false,
  subscriptionProvider = "",
): WorkspaceModelSource {
  if (codexSubscription) return subscriptionProvider === "claude" ? "claude-subscription" : "subscription";
  if (harness === "AGENT_HARNESS_SUPERPLANE") return "hosted";
  if (harness && harness !== "AGENT_HARNESS_UNSPECIFIED") return "own-key";
  return anyProviderConnected ? "own-key" : "hosted";
}

export function workspaceModelSourceLabel(source: WorkspaceModelSource) {
  if (source === "subscription") return "ChatGPT subscriptions";
  if (source === "claude-subscription") return "Claude subscriptions";
  return source === "hosted" ? "SuperPlane" : "Your API key";
}
