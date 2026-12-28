import { useMemo, useState } from "react";
import { useNavigate } from "react-router";
import { useAvailableIntegrations, useConnectedIntegrations, useCreateIntegration } from "@/hooks/useIntegrations";
import { usePermissions } from "@/contexts/usePermissions";
import { useReportPageReady } from "@/hooks/useReportPageReady";
import type { IntegrationsIntegrationDefinition } from "@/api-client/types.gen";
import { getApiErrorMessage } from "@/lib/errors";
import { showErrorToast } from "@/lib/toast";
import {
  isCapabilityBasedIntegrationDefinition,
  usesHostedGitHubAppInstall,
  usesHostedJiraOAuth,
  usesSlackOAuth,
  usesPrivateGitHubAppWizard,
} from "@/lib/integrations";
import { connectPrivateGitHubApp } from "@/lib/privateGitHubApp";
import { integrationDetailPath, integrationSetupPath, useIntegrationsBasePath } from "@/lib/integrationSettingsPaths";
import { getNextIntegrationName } from "@/pages/organization/settings/components/IntegrationSetup/lib";
import { buildIntegrationCatalog, filterIntegrationCatalog, integrationNameSet } from "@/lib/integrationCatalog";
import { startSlackOAuth } from "@/lib/slackOAuth";
import { startDirectJiraConnect } from "@/lib/startDirectJiraConnect";
import { useMe } from "@/hooks/useMe";

export function useIntegrationCatalog(organizationId: string) {
  const navigate = useNavigate();
  const { data: me } = useMe();
  const integrationsBasePath = useIntegrationsBasePath(organizationId);
  const { canAct, isLoading: permissionsLoading } = usePermissions();
  const [selectedIntegration, setSelectedIntegration] = useState<IntegrationsIntegrationDefinition | null>(null);
  const [filterQuery, setFilterQuery] = useState("");
  const canCreateIntegrations = canAct("integrations", "create");
  const canUpdateIntegrations = canAct("integrations", "update");

  const { data: availableIntegrations = [], isLoading: loadingAvailable } = useAvailableIntegrations();
  const { data: organizationIntegrations = [], isLoading: loadingInstalled } = useConnectedIntegrations(organizationId);
  const createIntegrationMutation = useCreateIntegration(organizationId, "integrations_page");
  const isLoading = loadingAvailable || loadingInstalled;
  const integrationNames = useMemo(() => integrationNameSet(organizationIntegrations), [organizationIntegrations]);
  const integrationCatalog = useMemo(
    () => buildIntegrationCatalog(availableIntegrations, organizationIntegrations),
    [availableIntegrations, organizationIntegrations],
  );
  const filteredIntegrationCatalog = useMemo(
    () => filterIntegrationCatalog(integrationCatalog, filterQuery),
    [filterQuery, integrationCatalog],
  );
  useReportPageReady(!isLoading && !permissionsLoading);

  const actions = useIntegrationCatalogActions({
    organizationId,
    integrationsBasePath,
    navigate,
    canCreateIntegrations,
    canUpdateIntegrations,
    currentUserId: me?.id,
    organizationIntegrations,
    integrationNames,
    setSelectedIntegration,
    createIntegrationMutation,
  });

  return {
    organizationId,
    isLoading,
    permissionsLoading,
    canCreateIntegrations,
    canUpdateIntegrations,
    filterQuery,
    setFilterQuery,
    integrationCatalog,
    filteredIntegrationCatalog,
    selectedIntegration,
    integrationNames,
    defaultName: selectedIntegration
      ? getNextIntegrationName(selectedIntegration.name || "integration", integrationNames)
      : "",
    createIntegrationMutation,
    handlePrivateAppClick: (definition?: IntegrationsIntegrationDefinition) =>
      startCatalogPrivateGitHubApp({
        organizationId,
        integrationsBasePath,
        navigate,
        integrationNames,
        organizationIntegrations: organizationIntegrations ?? [],
        currentUserId: me?.id,
        createIntegrationMutation,
        definition,
      }),
    ...actions,
  };
}

function useIntegrationCatalogActions({
  organizationId,
  integrationsBasePath,
  navigate,
  canCreateIntegrations,
  canUpdateIntegrations,
  currentUserId,
  organizationIntegrations,
  integrationNames,
  setSelectedIntegration,
  createIntegrationMutation,
}: {
  organizationId: string;
  integrationsBasePath: string;
  navigate: ReturnType<typeof useNavigate>;
  canCreateIntegrations: boolean;
  canUpdateIntegrations: boolean;
  currentUserId?: string;
  organizationIntegrations: ReturnType<typeof useConnectedIntegrations>["data"];
  integrationNames: Set<string>;
  setSelectedIntegration: (integration: IntegrationsIntegrationDefinition | null) => void;
  createIntegrationMutation: ReturnType<typeof useCreateIntegration>;
}) {
  return {
    handleConnectClick: (integration: IntegrationsIntegrationDefinition) => {
      if (!canCreateIntegrations) {
        return;
      }
      if (usesSlackOAuth(integration)) {
        if (createIntegrationMutation.isPending) return;
        void startSlackOAuth({
          returnTo: integrationsBasePath,
          existingNames: integrationNames,
          create: async (payload) => (await createIntegrationMutation.mutateAsync(payload)).data,
        }).catch((error) => {
          showErrorToast(getApiErrorMessage(error, "SuperPlane could not connect to Slack. Try again."));
        });
        return;
      }
      if (usesHostedGitHubAppInstall(integration)) {
        startCatalogPrivateGitHubApp({
          organizationId,
          integrationsBasePath,
          navigate,
          integrationNames,
          organizationIntegrations: organizationIntegrations ?? [],
          currentUserId,
          createIntegrationMutation,
          definition: integration,
        });
        return;
      }
      if (
        startCatalogHostedJiraConnect({
          integration,
          organizationId,
          integrationsBasePath,
          integrationNames,
          organizationIntegrations,
          navigate,
          createIntegrationMutation,
        })
      ) {
        return;
      }
      if (isCapabilityBasedIntegrationDefinition(integration)) {
        if (!integration.name) {
          return;
        }
        navigate(integrationSetupPath(integrationsBasePath, integration.name));
        return;
      }
      setSelectedIntegration(integration);
    },
    handleCloseModal: () => {
      setSelectedIntegration(null);
      createIntegrationMutation.reset();
    },
    openCreatedIntegration: (integrationId: string) =>
      navigate(integrationDetailPath(integrationsBasePath, integrationId)),
    openInstance: (providerName: string | undefined, integrationId: string | undefined, inSetup: boolean) => {
      if (!canUpdateIntegrations) {
        return;
      }
      if (providerName && inSetup) {
        navigate(integrationSetupPath(integrationsBasePath, providerName), { state: { integrationId } });
        return;
      }
      if (integrationId) {
        navigate(integrationDetailPath(integrationsBasePath, integrationId), { state: { tab: "configuration" } });
      }
    },
  };
}

function startCatalogHostedJiraConnect({
  integration,
  organizationId,
  integrationsBasePath,
  integrationNames,
  organizationIntegrations,
  navigate,
  createIntegrationMutation,
}: {
  integration: IntegrationsIntegrationDefinition;
  organizationId: string;
  integrationsBasePath: string;
  integrationNames: Set<string>;
  organizationIntegrations: ReturnType<typeof useConnectedIntegrations>["data"];
  navigate: ReturnType<typeof useNavigate>;
  createIntegrationMutation: ReturnType<typeof useCreateIntegration>;
}): boolean {
  if (!usesHostedJiraOAuth(integration)) {
    return false;
  }

  void startDirectJiraConnect({
    organizationId,
    returnTo: integrationsBasePath,
    existingNames: integrationNames,
    connected: organizationIntegrations ?? [],
    onExistingReady: (integrationId) => {
      navigate(integrationDetailPath(integrationsBasePath, integrationId));
    },
    create: async (payload) => {
      const response = await createIntegrationMutation.mutateAsync(payload);
      return response.data;
    },
  }).catch((error) => {
    showErrorToast(getApiErrorMessage(error, "Failed to connect Jira"));
  });
  return true;
}

function startCatalogPrivateGitHubApp({
  organizationId,
  integrationsBasePath,
  navigate,
  integrationNames,
  organizationIntegrations,
  currentUserId,
  createIntegrationMutation,
  definition,
}: {
  organizationId: string;
  integrationsBasePath: string;
  navigate: ReturnType<typeof useNavigate>;
  integrationNames: Set<string>;
  organizationIntegrations: NonNullable<ReturnType<typeof useConnectedIntegrations>["data"]>;
  currentUserId?: string;
  createIntegrationMutation: ReturnType<typeof useCreateIntegration>;
  definition?: IntegrationsIntegrationDefinition;
}) {
  void connectPrivateGitHubApp({
    useWizard: usesPrivateGitHubAppWizard(definition),
    organizationId,
    returnTo: integrationsBasePath,
    integrationsBasePath,
    existingNames: integrationNames,
    connected: organizationIntegrations,
    currentUserId,
    goTo: navigate,
    create: async (payload) => {
      const response = await createIntegrationMutation.mutateAsync(payload);
      return response.data;
    },
  }).catch((error) => {
    showErrorToast(getApiErrorMessage(error, "Failed to connect GitHub"));
  });
}
