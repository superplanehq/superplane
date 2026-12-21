import { useCallback, useEffect, useRef, type Dispatch, type SetStateAction } from "react";

import { usePermissions } from "@/contexts/usePermissions";
import { useFactoryOwnerEligibility } from "@/hooks/useFactoryOwnerEligibility";
import { confirmedEligibleOwner } from "@/lib/subscriptionAssignment";
import type { OrganizationsIntegration } from "@/api-client";
import type { IntegrationSelections } from "@/pages/home/homeIntegrationStatus";

import type { OnboardingModelOptions } from "./useOnboardingModelSources";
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
  modelOptions: OnboardingModelOptions;
  agentCredentialChoice: OnboardingAgentCredentialChoice | null;
  loading: boolean;
  setSelections: SetSelections;
  connectedIntegrations: OrganizationsIntegration[];
  agentIntegrationId: string | undefined;
}) {
  const provider = subscriptionProviderForChoice(args.agentCredentialChoice);
  const cursor = useOnboardingCursorOwner(args.organizationId, args.modelOptions.cursor ? args.factoryId : "");
  const [selectedModel, selectModel] = useOnboardingAgentModel(args.factoryId);
  const subscription =
    provider === "cursor"
      ? { provider, ...cursor }
      : provider && { provider, ready: args.modelOptions[provider]?.ready === true, loading: args.loading };
  const agent = useOnboardingAgentContext(args.organizationId, args.connected, {
    selectedModel,
    hostedAvailable: args.modelOptions.hosted,
    preferOwnKey: args.agentCredentialChoice === "own-key",
    subscription,
  });
  const onSelectionsChange = useSavedAgentSelectionChange(
    args.factoryId,
    args.setSelections,
    args.connectedIntegrations,
    args.agentIntegrationId,
  );
  return { agent, cursorReady: cursor.checked ? cursor.ready : undefined, selectModel, onSelectionsChange };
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

function useOnboardingCursorOwner(organizationId: string, factoryId: string) {
  const { currentUserId } = usePermissions();
  const eligibility = useFactoryOwnerEligibility(organizationId, factoryId, undefined, true, {
    subscriptionProvider: "cursor",
  });
  const defaultOwnerId = confirmedEligibleOwner(eligibility, currentUserId);
  return {
    checked: eligibility.isFetched,
    loading: eligibility.isFetching,
    ready: Boolean(defaultOwnerId),
    defaultOwnerId,
  };
}
