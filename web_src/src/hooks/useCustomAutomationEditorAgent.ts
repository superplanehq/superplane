import { useContext, useMemo } from "react";
import type { FactoriesFactoryAppTemplateAgent, FactoriesFactoryOnboarding } from "@/api-client";
import {
  ClaudeSubscriptionAccessContext,
  CursorSubscriptionAccessContext,
} from "@/pages/factories/subscriptions/subscriptionActionContext";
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
  const needsConnections = automationEditorNeedsConnections(onboarding, automationId, saved);
  const { data: connections, isError } = useConnectedIntegrations(organizationId, { enabled: needsConnections });
  const agent = useMemo(
    () => (automationId ? saved : workspaceAgentFromOnboarding(onboarding, connections)),
    [automationId, saved, onboarding, connections],
  );
  const configuredComponent = agent?.component;
  const blocked = useBlockedAgent(agent);
  if (blocked) return { agent: undefined, configuredComponent, customProvider: false, ready: false, ...blocked };
  const needsProvider = agent?.component === "runnerOpenRouter" && agent.credentialSource === "integration";
  const connection = needsProvider
    ? connections?.find(({ metadata }) => metadata?.name === agent.credentialIntegrationName)
    : undefined;
  return {
    agent,
    configuredComponent,
    customProvider: connection?.metadata?.integrationName === "customLlm",
    blockedAccess: undefined,
    blockedProvider: undefined,
    ready:
      !!configuredComponent && (!needsConnections || (!!connections && !isError)) && (!needsProvider || !!connection),
  };
}

function useBlockedAgent(agent?: FactoriesFactoryAppTemplateAgent) {
  const access = useContext(ClaudeSubscriptionAccessContext);
  const cursor = useContext(CursorSubscriptionAccessContext);
  if (usesClaudeSubscription(agent) && !access.enabled) {
    return { blockedAccess: access, blockedProvider: "claude" as const };
  }
  if (agent?.component === "runnerCursor" && !cursor.enabled) {
    return { blockedAccess: cursor, blockedProvider: "cursor" as const };
  }
  return undefined;
}
