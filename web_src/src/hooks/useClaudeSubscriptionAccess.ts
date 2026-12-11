import { FEATURE_CLAUDE_CODE_BYOS } from "@/lib/experimentalFeatures";
import { hasHostedDefaultModel } from "@/lib/hostedLLMModels";
import { useExperimentalFeature } from "./useExperimentalFeature";
import { useOrganizationWorkspaceUsage } from "./useOrganizationWorkspaceUsage";
import { useOrganizationId } from "./useOrganizationId";

function useClaudeSubscriptionOptIn(organizationId?: string) {
  const { has, isLoading, organizationReady, retryOrganization } = useExperimentalFeature(organizationId);
  if (isLoading) return { message: "Checking model access..." };
  if (!organizationReady) return { message: "Could not check model access.", retry: retryOrganization };
  return { enabled: has(FEATURE_CLAUDE_CODE_BYOS) };
}

export function useClaudeSubscriptionAccess(organizationId?: string, action: "use" | "switch" = "use") {
  const routeOrganizationId = useOrganizationId();
  const id = organizationId || routeOrganizationId || "";
  const optIn = useClaudeSubscriptionOptIn(id);
  const usage = useOrganizationWorkspaceUsage(id);
  const workspace = usage.isSuccess && !usage.isError ? usage.data : undefined;
  const noHostedDefault = workspace && !hasHostedDefaultModel(workspace);
  if (action === "switch") {
    return noHostedDefault && workspace.selfHosted === true ? { enabled: true } : optIn;
  }
  if (noHostedDefault) return { enabled: true };
  if (optIn.enabled !== false) return optIn;
  if (id && usage.isPending) return { message: "Checking model access..." };
  if (usage.isError) {
    return { message: "Could not check model access.", retry: () => void usage.refetch() };
  }
  return optIn;
}
