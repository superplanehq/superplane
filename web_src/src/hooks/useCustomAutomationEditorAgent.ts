import { useContext, useMemo } from "react";
import type { FactoriesFactoryAppTemplateAgent, FactoriesFactoryOnboarding } from "@/api-client";
import { ClaudeSubscriptionEnabledContext } from "@/pages/factories/subscriptions/subscriptionActionContext";
import { MODEL_SOURCE_UNAVAILABLE } from "@/lib/subscriptionAssignment";
import { workspaceAgentFromOnboarding } from "@/pages/factories/lib/customAutomation";
import { useConnectedIntegrations } from "./useIntegrations";

function automationEditorNeedsConnections(
  onboarding: FactoriesFactoryOnboarding | undefined,
  automationId: string | undefined,
  saved: FactoriesFactoryAppTemplateAgent | undefined,
): boolean {
  if (automationId) {
    return saved?.component === "runnerOpenRouter" && saved.credentialSource === "integration";
  }

  return (
    !!onboarding &&
    !onboarding.codexSubscription &&
    (!!onboarding.agentIntegrationId || onboarding.agentHarness !== "AGENT_HARNESS_SUPERPLANE")
  );
}

function usesClaudeSubscription(agent: FactoriesFactoryAppTemplateAgent | undefined): boolean {
  return agent?.component === "runnerClaudeCode" && agent.credentialSource === "subscription";
}

export function useCustomAutomationEditorAgent(
  organizationId: string,
  onboarding: FactoriesFactoryOnboarding | undefined,
  automationId: string | undefined,
  saved: FactoriesFactoryAppTemplateAgent | undefined,
) {
  const claudeEnabled = useContext(ClaudeSubscriptionEnabledContext);
  const needsConnections = automationEditorNeedsConnections(onboarding, automationId, saved);
  const { data: connections, isError } = useConnectedIntegrations(organizationId, { enabled: needsConnections });
  const agent = useMemo(
    () => (automationId ? saved : workspaceAgentFromOnboarding(onboarding, connections)),
    [automationId, saved, onboarding, connections],
  );
  if (!claudeEnabled && usesClaudeSubscription(agent)) {
    return { agent: undefined, customProvider: false, ready: false, unavailable: MODEL_SOURCE_UNAVAILABLE };
  }
  const needsProvider = agent?.component === "runnerOpenRouter" && agent.credentialSource === "integration";
  const connection = needsProvider
    ? connections?.find(({ metadata }) => metadata?.name === agent.credentialIntegrationName)
    : undefined;
  return {
    agent,
    customProvider: connection?.metadata?.integrationName === "customLlm",
    ready: !!agent?.component && (!needsConnections || (!!connections && !isError)) && (!needsProvider || !!connection),
  };
}
