import { useState, useCallback, useEffect, useRef, type Dispatch, type SetStateAction } from "react";

import { usePermissions } from "@/contexts/usePermissions";
import { useCursorSubscriptionAccess } from "@/hooks/useCursorSubscriptionAccess";
import { useFactoryOwnerEligibility } from "@/hooks/useFactoryOwnerEligibility";
import { confirmedEligibleOwner } from "@/lib/subscriptionAssignment";
import type { OrganizationsIntegration } from "@/api-client";
import type { IntegrationSelections } from "@/pages/home/homeIntegrationStatus";

import { claudeConnectionReady, useClaudeConnection } from "../../claude/useClaudeConnection";
import { codexSubscriptionReady, useFactoryCodexConnection } from "./useFactoryCodexConnection";
import { useOnboardingAgentModel } from "./onboardingAgentModel";
import {
  AGENT_PROVIDER_IDS,
  subscriptionProviderForChoice,
  type OnboardingAgentCredentialChoice,
} from "./onboardingAgentReadiness";
import type { IntegrationId } from "./onboardingFixtures";
import { restoreSavedAgentSelection } from "./onboardingStatus";
import { useOnboardingAgentContext } from "./useOnboardingAgentPlan";

type SetSelections = Dispatch<SetStateAction<IntegrationSelections>>;

/** Keep a saved provider key when the connection list syncs during onboarding. */
export function useOnboardingAgentPageState(args: {
  organizationId: string;
  factoryId: string;
  connected: Set<IntegrationId>;
  customProvider: boolean;
  agentCredentialChoice: OnboardingAgentCredentialChoice | null;
  subscriptionOffered: boolean;
  savedOwnerId?: string;
  setSelections: SetSelections;
  connectedIntegrations: OrganizationsIntegration[];
  agentIntegrationId: string | undefined;
}) {
  const provider = subscriptionProviderForChoice(args.agentCredentialChoice);
  const cursorAccess = useCursorOnboarding(
    args.organizationId,
    args.factoryId,
    provider === "cursor",
    args.savedOwnerId,
  );
  const cursor = args.subscriptionOffered ? cursorAccess.cursor : undefined;
  const codex = useFactoryCodexConnection(args.organizationId, args.factoryId, args.subscriptionOffered);
  const claude = useClaudeConnection(args.organizationId, args.subscriptionOffered);
  const subscriptionReady = onboardingSubscriptionReady(codex.query);
  const claudeSubscriptionReady = !claude.query.isError && claudeConnectionReady(claude.query.data);
  const subscription =
    provider === "cursor"
      ? { provider, ready: cursor?.ready === true, loading: cursorAccess.loading, defaultOwnerId: cursor?.ownerId }
      : provider && args.subscriptionOffered
        ? {
            provider,
            ready: provider === "claude" ? claudeSubscriptionReady : subscriptionReady,
            loading: provider === "claude" ? claude.query.isPending : codex.query.isPending,
          }
        : undefined;
  const preferOwnKey = args.agentCredentialChoice === "own-key";
  const [selectedModel, selectModel] = useOnboardingAgentModel(args.factoryId);
  const agent = useOnboardingAgentContext(args.organizationId, args.connected, preferOwnKey, args.customProvider, {
    selectedModel,
    subscription,
  });
  const onSelectionsChange = useSavedAgentSelectionChange(
    args.factoryId,
    args.setSelections,
    args.connectedIntegrations,
    args.agentIntegrationId,
  );
  return { agent, cursor, subscriptionReady, claudeSubscriptionReady, selectModel, onSelectionsChange };
}

function useSavedAgentSelectionChange(
  factoryId: string,
  setSelections: SetSelections,
  connectedIntegrations: OrganizationsIntegration[],
  agentIntegrationId: string | undefined,
) {
  const storageKey = `superplane:onboarding-agent-integration:${factoryId}`;
  const connectedIntegrationsRef = useRef(connectedIntegrations);
  connectedIntegrationsRef.current = connectedIntegrations;
  const savedAgentIntegrationIdRef = useRef(agentIntegrationId);
  const rememberedId = localStorage.getItem(storageKey) ?? undefined;
  const rememberedIntegrationReady = connectedIntegrations.some(
    (instance) => instance.metadata?.id === rememberedId && instance.status?.state === "ready",
  );
  savedAgentIntegrationIdRef.current = rememberedIntegrationReady ? rememberedId : agentIntegrationId;
  const onSelectionsChange = useCallback(
    (next: IntegrationSelections) => {
      const provider = AGENT_PROVIDER_IDS.find((id) => next[id]?.ready);
      const selectedId = provider ? next[provider]?.id : undefined;
      if (selectedId) {
        localStorage.setItem(storageKey, selectedId);
        savedAgentIntegrationIdRef.current = selectedId;
      }
      setSelections(
        restoreSavedAgentSelection(next, connectedIntegrationsRef.current, savedAgentIntegrationIdRef.current) ?? next,
      );
    },
    [setSelections, storageKey],
  );
  useEffect(() => {
    setSelections(
      (current) =>
        restoreSavedAgentSelection(current, connectedIntegrations, savedAgentIntegrationIdRef.current) ?? current,
    );
  }, [agentIntegrationId, connectedIntegrations, setSelections, storageKey]);
  return onSelectionsChange;
}

function onboardingSubscriptionReady(query: ReturnType<typeof useFactoryCodexConnection>["query"]): boolean {
  const connection = query.data;
  return (
    !query.isError &&
    connection?.eligible === true &&
    !connection.revocationPending &&
    codexSubscriptionReady(connection) &&
    Boolean(connection.availableModels?.length)
  );
}

function useCursorOnboarding(organizationId: string, factoryId: string, selected: boolean, savedOwnerId?: string) {
  const { currentUserId } = usePermissions();
  const { enabled, isLoading } = useCursorSubscriptionAccess(organizationId);
  const [chosenOwner, setOwnerId] = useState<string>();
  const eligibility = useFactoryOwnerEligibility(
    organizationId,
    enabled && selected ? factoryId : "",
    undefined,
    true,
    { subscriptionProvider: "cursor" },
  );
  if (!enabled) return { cursor: undefined, loading: Boolean(isLoading) };
  const ownerId = chosenOwner ?? savedOwnerId ?? confirmedEligibleOwner(eligibility, currentUserId) ?? "";
  return {
    loading: eligibility.isFetching,
    cursor: {
      factoryId,
      ownerId,
      setOwnerId,
      ready: !eligibility.isFetching && Boolean(confirmedEligibleOwner(eligibility, ownerId)),
      automations: eligibility.data?.affectedAutomations,
    },
  };
}
