import type { SubscriptionProvider } from "@/lib/subscriptionAssignment";
import { createContext, useContext } from "react";
import { getApiErrorReason } from "@/lib/errors";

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

const connectionReasons = new Map<string, SubscriptionProvider>([
  ["CODEX_CONNECTION_REQUIRED", "codex"],
  ["CLAUDE_CONNECTION_REQUIRED", "claude"],
  ["CURSOR_CONNECTION_REQUIRED", "cursor"],
]);

/** Let the server validate ownership restrictions before offering a connection. */
export function useSubscriptionActionGuard(organizationId: string, factoryId: string) {
  const connect = useContext(SubscriptionActionContext);
  return async <Result>(action: () => Promise<Result>): Promise<Result> => {
    try {
      return await action();
    } catch (error) {
      const provider = connectionReasons.get(getApiErrorReason(error) ?? "");
      if (!connect || !provider) throw error;
      const connected = await connect(organizationId, factoryId, provider);
      if (connected === undefined) throw error;
      if (!connected) throw new SubscriptionActionCancelled();
      // The request runs all validation again against the refreshed connection.
      return action();
    }
  };
}
