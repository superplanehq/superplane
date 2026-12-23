import { useConnectedIntegrations } from "@/hooks/useIntegrations";
import type { SubscriptionProvider } from "@/lib/subscriptionAssignment";
import type { OnboardingModelOptions } from "./useOnboardingModelSources";
import { showErrorToast } from "@/lib/toast";
import {
  selectReadyIntegrationInstance,
  type useIntegrationConnectDialog,
} from "@/pages/home/useIntegrationConnectDialog";
import { Fragment, createElement, useEffect, useMemo, useState } from "react";

import { SubscriptionConnectionSetupDialog } from "../../subscriptions/SubscriptionConnectionSetupDialog";
import { OnboardingConnectDialogs } from "./CustomProviderConnectDialog";
import { AGENT_PROVIDER_IDS } from "./onboardingAgentReadiness";
import type { IntegrationId } from "./onboardingFixtures";
import type { useOnboardingIntegrationSelections } from "./useOnboardingIntegrationSelections";

/**
 * Setup only needs the keys that make an agent run. The Anthropic admin key
 * serves usage and cost reports, so users add it later in organization settings.
 */
export const ONBOARDING_HIDDEN_CONFIGURATION_FIELDS: Record<string, string[]> = {
  claude: ["adminKey"],
};

export function useTrimmedIntegrationNames(organizationId: string) {
  const { data: connectedIntegrations = [] } = useConnectedIntegrations(organizationId, {
    enabled: Boolean(organizationId),
  });
  const existingIntegrationNames = useMemo(
    () =>
      new Set(
        connectedIntegrations
          .map((item) => item.metadata?.name?.trim())
          .filter((name): name is string => Boolean(name)),
      ),
    [connectedIntegrations],
  );
  return { connectedIntegrations, existingIntegrationNames };
}

export function useOnboardingConnectionDialogs(args: {
  organizationId: string;
  factoryId: string;
  options: OnboardingModelOptions;
  cursorReady?: boolean;
  onConnected: () => void;
  connect: ReturnType<typeof useIntegrationConnectDialog>;
  integrations: ReturnType<typeof useOnboardingIntegrationSelections>;
  connectedIntegrations: Parameters<typeof selectReadyIntegrationInstance>[0];
  existingIntegrationNames: Set<string>;
}) {
  const { options, cursorReady, onConnected, connect, integrations, connectedIntegrations, existingIntegrationNames } =
    args;
  const [subscriptionDialog, setSubscriptionDialog] = useState<SubscriptionProvider | null>(null);
  const [keyDialog, setKeyDialog] = useState<"customLlm" | "bedrock" | null>(null);
  const newConnection = options.providers.find(
    (id) => integrations.connected.has(id) && !options.readyProviders.includes(id),
  );
  useEffect(() => {
    if (newConnection) onConnected();
  }, [newConnection, onConnected]);

  const requestConnect = (id: IntegrationId) => {
    if (AGENT_PROVIDER_IDS.some((provider) => provider === id && !options.providers.includes(provider))) {
      showErrorToast("Your organization does not have access to provider credentials. Contact your administrator.");
      return false;
    }
    if (id !== "customLlm" && id !== "bedrock") return connect.requestConnect(id);
    const existing = selectReadyIntegrationInstance(connectedIntegrations, integrations.selections, id);
    if (existing) {
      integrations.setSelections(existing);
      // True means the browser left this page. A saved connection stays here.
      return false;
    }
    setKeyDialog(id);
    return false;
  };

  return {
    requestConnect,
    subscription: {
      codex: options.codex && { ...options.codex, connect: () => setSubscriptionDialog("codex") },
      claude: options.claude && { ...options.claude, connect: () => setSubscriptionDialog("claude") },
      cursor:
        options.cursor && cursorReady !== undefined
          ? { ready: cursorReady, connect: () => setSubscriptionDialog("cursor") }
          : undefined,
    },
    integrationDialogs: createElement(
      Fragment,
      null,
      createElement(OnboardingConnectDialogs, {
        connectDialogs: connect.dialogs,
        customProviderOpen: keyDialog === "customLlm",
        bedrockOpen: keyDialog === "bedrock",
        organizationId: args.organizationId,
        existingNames: existingIntegrationNames,
        selections: integrations.selections,
        onSelectionsChange: integrations.setSelections,
        onCloseCustomProvider: () => setKeyDialog(null),
        onCloseBedrock: () => setKeyDialog(null),
      }),
      subscriptionDialog && options[subscriptionDialog]
        ? createElement(SubscriptionConnectionSetupDialog, {
            provider: subscriptionDialog,
            organizationId: args.organizationId,
            factoryId: args.factoryId,
            open: true,
            onOpenChange: (open) => {
              if (!open) setSubscriptionDialog(null);
            },
            onConnected: () => {
              setSubscriptionDialog(null);
              onConnected();
            },
          })
        : null,
    ),
  };
}
