import { useState } from "react";
import type { FactoriesWorkspaceModelSource } from "@/api-client";
import { useOrganization } from "@/hooks/useOrganizationData";
import { useIntegrationConnectDialog } from "@/pages/home/useIntegrationConnectDialog";
import { FirstRunAgentScreen } from "./first-run/FirstRunAgentScreen";
import { repositorySphereFor } from "./first-run/firstRunSphereFor";
import type { OnboardingAgentCredentialChoice } from "./onboardingAgentReadiness";
import {
  ONBOARDING_HIDDEN_CONFIGURATION_FIELDS,
  useOnboardingConnectionDialogs,
  useTrimmedIntegrationNames,
} from "./useOnboardingConnectionDialogs";
import { useOnboardingIntegrationSelections } from "./useOnboardingIntegrationSelections";
import { onboardingModelOptions } from "./useOnboardingModelSources";

export function CLIConnectAgent({
  organizationId: requestOrganizationId,
  repository,
  connectable,
  busy,
  checkConnection,
  notice,
}: {
  organizationId: string;
  repository?: string;
  connectable?: FactoriesWorkspaceModelSource[];
  busy: boolean;
  checkConnection: () => void;
  notice?: string;
}) {
  // Provider callbacks look up the return link by organization slug.
  const { data: organization, isLoading } = useOrganization(requestOrganizationId);
  const organizationId = organization?.metadata?.slug ?? (isLoading ? "" : requestOrganizationId);
  const [choice, setChoice] = useState<OnboardingAgentCredentialChoice | null>(null);
  const options = onboardingModelOptions({ connectable });
  const integrations = useOnboardingIntegrationSelections(organizationId, undefined);
  const connections = useTrimmedIntegrationNames(organizationId);
  const connect = useIntegrationConnectDialog({
    organizationId,
    returnTo: window.location.pathname,
    integrationNames: options.providers,
    manualSelectionNames: options.providers,
    selections: integrations.selections,
    onSelectionsChange: integrations.setSelections,
    hiddenConfigurationFields: ONBOARDING_HIDDEN_CONFIGURATION_FIELDS,
  });
  const dialogs = useOnboardingConnectionDialogs({
    organizationId,
    factoryId: "",
    options,
    onConnected: checkConnection,
    integrations,
    connect,
    ...connections,
  });
  return (
    <>
      <FirstRunAgentScreen
        organizationId={organizationId}
        setup={{ connected: integrations.connected, agentReady: false }}
        chrome={{ stepIndex: 0, stepCount: 1 }}
        sphere={repositorySphereFor(repository)}
        saving={busy}
        loading={isLoading || connect.connectionsLoading}
        hostedAgentReady={false}
        providers={options.providers}
        subscription={dialogs.subscription}
        modelSource={{ offered: false, choice, onSelect: setChoice }}
        onRequestConnect={dialogs.requestConnect}
        checkConnection
        notice={notice}
        onContinue={checkConnection}
      />
      {dialogs.integrationDialogs}
    </>
  );
}
