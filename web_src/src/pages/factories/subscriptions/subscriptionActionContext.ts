import type { FactoriesFactoryOnboarding } from "@/api-client";
import { workspaceSubscriptionProvider, type SubscriptionProvider } from "@/lib/subscriptionAssignment";
import { createContext, useContext } from "react";
import { getApiErrorReason } from "@/lib/errors";
import type { useClaudeSubscriptionAccess } from "@/hooks/useClaudeSubscriptionAccess";

export const ClaudeSubscriptionAccessContext = createContext<ReturnType<typeof useClaudeSubscriptionAccess>>({
  enabled: false,
});

export function useWorkspaceSubscription(onboarding?: FactoriesFactoryOnboarding): SubscriptionProvider | undefined {
  const { enabled: claudeEnabled } = useContext(ClaudeSubscriptionAccessContext);
  if (!onboarding?.codexSubscription) return undefined;
  const provider = workspaceSubscriptionProvider(onboarding);
  return provider === "claude" && !claudeEnabled ? undefined : provider;
}

export class SubscriptionActionCancelled extends Error {
  constructor() {
    super("Subscription connection canceled.");
    this.name = "SubscriptionActionCancelled";
  }
}

export function isSubscriptionActionCancelled(error: unknown): boolean {
  return error instanceof SubscriptionActionCancelled;
}

export const SubscriptionActionContext = createContext<
  | ((
      organizationId: string,
      factoryId: string,
      provider: SubscriptionProvider,
      stage?: "prompt" | "setup",
    ) => Promise<boolean | undefined>)
  | null
>(null);

/** Let the server validate ownership restrictions before offering a connection. */
export function useSubscriptionActionGuard(organizationId: string, factoryId: string) {
  const connect = useContext(SubscriptionActionContext);
  return async <Result>(action: () => Promise<Result>): Promise<Result> => {
    try {
      return await action();
    } catch (error) {
      const reason = getApiErrorReason(error);
      if (!connect || (reason !== "CODEX_CONNECTION_REQUIRED" && reason !== "CLAUDE_CONNECTION_REQUIRED")) throw error;
      const provider = reason === "CLAUDE_CONNECTION_REQUIRED" ? "claude" : "codex";
      const connected = await connect(organizationId, factoryId, provider);
      if (connected === undefined) throw error;
      if (!connected) throw new SubscriptionActionCancelled();
      // The request runs all validation again against the refreshed connection.
      return action();
    }
  };
}
