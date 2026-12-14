import { Navigate, Route } from "react-router";

import { RequireAnyPermission, RequirePermission } from "@/components/PermissionGate";
import { RequireExperimentalFeature } from "@/components/RequireExperimentalFeature";
import {
  FEATURE_CLAUDE_CODE_BYOS,
  FEATURE_CURSOR,
  FEATURE_MODEL_STATUS,
  FEATURE_SUPERPLANE_MCP_SERVER,
} from "@/lib/experimentalFeatures";
import {
  FactorySettingsAccountNotificationsPage,
  FactorySettingsAccountProfilePage,
  FactorySettingsAccountSecurityPage,
  FactorySettingsGeneralPage,
  FactorySettingsConnectPage,
  FactorySettingsMCPPage,
  FactorySettingsSkillsPage,
  OrganizationSettingsOverviewPage,
} from "@/pages/factories";
import {
  OrganizationIntegrationDetailsPage,
  OrganizationIntegrationSetupPage,
} from "@/pages/factories/pages/organizationSettings/organizationSettingsRoutePages";
import { OrganizationSettingsIntegrationsPage } from "@/pages/factories/pages/organizationSettings/OrganizationSettingsIntegrationsPage";
import { OrganizationSettingsWorkspaceUsagePage } from "@/pages/factories/pages/organizationSettings/OrganizationSettingsWorkspaceUsagePage";
import { OrganizationSettingsBillingPage } from "@/pages/factories/pages/organizationSettings/OrganizationSettingsBillingPage";
import { OrganizationSettingsUsagePage } from "@/pages/factories/pages/organizationSettings/OrganizationSettingsUsagePage";
import {
  FactoryOrganizationApiKeyDetailPage,
  FactoryOrganizationFleetsPage,
  FactoryOrganizationApiKeysPage,
  FactoryOrganizationLLMModelsPage,
  FactoryOrganizationModelStatusPage,
  FactoryOrganizationMembersPage,
  FactoryOrganizationSecretDetailPage,
  FactoryOrganizationSecretsPage,
} from "@/pages/factories/pages/settings/FactoryOrganizationSettingsPages";
import {
  AccountLinkedAccountsRedirect,
  LegacyFactorySettingsRedirect,
  OrganizationUsageRedirect,
  OrganizationModelsRedirect,
  WorkspaceAgentMcpConnectionRedirect,
  WorkspaceAgentSettingsRedirect,
  WorkspaceAgentSkillRedirect,
  WorkspaceGitHubSyncSettingsRedirect,
  WorkspaceAutomationsSettingsRedirect,
  WorkspaceSpendingRedirect,
} from "@/pages/factories/pages/settings/FactorySettingsRedirects";
import { BillingProductSettingsRoute } from "@/pages/factories/pages/settings/BillingProductSettingsRoute";
import { LegacyAgentResourcesRedirect } from "@/pages/factories/pages/settings/LegacyAgentResourcesRedirect";
import { FactorySettingsIndexRoute } from "@/pages/factories/pages/settings/MobileSettingsIndexPage";
import { FactorySettingsAccountCodexUsagePage } from "./FactorySettingsAccountCodexUsagePage";
import { FactorySettingsAccountCursorPage } from "./FactorySettingsAccountCursorPage";
import { FactorySettingsWebhooksPage } from "./FactorySettingsWebhooksPage";
import { FactorySettingsAccountClaudePage } from "./FactorySettingsAccountClaudePage";
import { FactorySettingsSsoPage } from "./sso/FactorySettingsSsoPage";
import { LegacyRepositorySettingsRoute } from "./LegacyRepositorySettingsRoute";

export const factorySettingsSectionRoutes = [
  <Route
    key="factory-settings-workspace-github-sync"
    path="workspace/github-sync"
    element={<WorkspaceGitHubSyncSettingsRedirect />}
  />,
  ...(
    [
      ["organization/fleets", "catalog"],
      ["organization/fleets/:fleetId", "fleet"],
    ] as const
  ).map(([path, detail]) => (
    <Route
      key={path}
      path={path}
      element={
        <RequirePermission resource="org" action="read">
          <FactoryOrganizationFleetsPage detail={detail} />
        </RequirePermission>
      }
    />
  )),
  <Route
    key="factory-settings-runner-redirect"
    path="organization/fleets/:fleetId/runners/:runnerId"
    element={
      <RequirePermission resource="org" action="read">
        <Navigate to="../.." relative="path" replace />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-account-codex-usage"
    path="account/codex-usage"
    element={<FactorySettingsAccountCodexUsagePage />}
  />,
  <Route
    key="factory-settings-account-claude-code"
    path="account/claude-code"
    element={
      <RequireExperimentalFeature featureId={FEATURE_CLAUDE_CODE_BYOS}>
        <FactorySettingsAccountClaudePage />
      </RequireExperimentalFeature>
    }
  />,
  <Route
    key="factory-settings-account-cursor"
    path="account/cursor"
    element={
      <RequireExperimentalFeature featureId={FEATURE_CURSOR}>
        <FactorySettingsAccountCursorPage />
      </RequireExperimentalFeature>
    }
  />,
  <Route key="factory-settings-index" index element={<FactorySettingsIndexRoute />} />,
  <Route
    key="factory-settings-account-general"
    path="account/general"
    element={<Navigate to="../profile" replace />}
  />,
  <Route
    key="factory-settings-account-profile"
    path="account/profile"
    element={<FactorySettingsAccountProfilePage />}
  />,
  <Route
    key="factory-settings-account-linked-accounts"
    path="account/linked-accounts"
    element={<AccountLinkedAccountsRedirect />}
  />,
  <Route
    key="factory-settings-account-security"
    path="account/security"
    element={<FactorySettingsAccountSecurityPage />}
  />,
  <Route
    key="factory-settings-account-notifications"
    path="account/notifications"
    element={<FactorySettingsAccountNotificationsPage />}
  />,
  <Route
    key="factory-settings-workspace-general"
    path="workspace/general"
    element={
      <RequirePermission resource="factories" action="update">
        <FactorySettingsGeneralPage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-workspace-repository"
    path="workspace/repository"
    element={
      <RequirePermission resource="factories" action="update">
        <LegacyRepositorySettingsRoute />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-workspace-agent-resources"
    path="workspace/agent-resources"
    element={<LegacyAgentResourcesRedirect />}
  />,
  <Route
    key="factory-settings-workspace-mcp-connection"
    path="workspace/mcp/:resourceId"
    element={<WorkspaceAgentMcpConnectionRedirect />}
  />,
  <Route
    key="factory-settings-workspace-mcp-legacy"
    path="workspace/mcp"
    element={
      <RequirePermission resource="factories" action="update">
        <FactorySettingsMCPPage />
      </RequirePermission>
    }
  />,
  <Route key="factory-settings-workspace-agent" path="workspace/agent" element={<WorkspaceAgentSettingsRedirect />} />,
  <Route
    key="factory-settings-workspace-superplane-mcp-server"
    path="workspace/superplane-mcp-server"
    element={
      <RequirePermission resource="factories" action="update">
        <RequireExperimentalFeature featureId={FEATURE_SUPERPLANE_MCP_SERVER}>
          <FactorySettingsConnectPage />
        </RequireExperimentalFeature>
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-workspace-webhooks"
    path="workspace/webhooks"
    element={
      <RequirePermission resource="factories" action="read">
        <FactorySettingsWebhooksPage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-workspace-connect-legacy"
    path="workspace/connect"
    element={<Navigate to="../superplane-mcp-server" replace />}
  />,
  <Route
    key="factory-settings-workspace-skills-new"
    path="workspace/skills/new"
    element={<WorkspaceAgentSkillRedirect />}
  />,
  <Route
    key="factory-settings-workspace-skills-edit"
    path="workspace/skills/:resourceId"
    element={<WorkspaceAgentSkillRedirect />}
  />,
  <Route
    key="factory-settings-workspace-skills-legacy"
    path="workspace/skills"
    element={
      <RequirePermission resource="factories" action="update">
        <FactorySettingsSkillsPage />
      </RequirePermission>
    }
  />,
  // Automations moved to the factory nav Automations tab; this URL now forwards there.
  <Route
    key="factory-settings-workspace-automations"
    path="workspace/automations"
    element={<WorkspaceAutomationsSettingsRedirect />}
  />,
  <Route key="factory-settings-workspace-spending" path="workspace/spending" element={<WorkspaceSpendingRedirect />} />,
  <Route
    key="factory-settings-workspace-usage"
    path="workspace/usage"
    element={
      <RequirePermission resource="org" action="read">
        <OrganizationSettingsUsagePage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-organization-general"
    path="organization/general"
    element={
      <RequirePermission resource="org" action="read">
        <OrganizationSettingsOverviewPage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-organization-sso"
    path="organization/sso"
    element={
      <RequirePermission resource="sso" action="read">
        <FactorySettingsSsoPage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-organization-members"
    path="organization/members"
    element={
      <RequirePermission resource="members" action="read">
        <FactoryOrganizationMembersPage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-organization-integrations"
    path="organization/integrations"
    element={
      <RequirePermission resource="integrations" action="read">
        <OrganizationSettingsIntegrationsPage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-workspace-models"
    path="workspace/models"
    element={
      <RequirePermission resource="factories" action="read">
        <FactoryOrganizationLLMModelsPage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-organization-model-status"
    path="organization/model-status"
    element={
      <RequirePermission resource="org" action="read">
        <RequireExperimentalFeature featureId={FEATURE_MODEL_STATUS}>
          <FactoryOrganizationModelStatusPage />
        </RequireExperimentalFeature>
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-organization-models"
    path="organization/models"
    element={<OrganizationModelsRedirect />}
  />,
  <Route
    key="factory-settings-organization-integration-setup"
    path="organization/integrations/:integrationName/setup"
    element={
      <RequireAnyPermission
        checks={[
          { resource: "integrations", action: "create" },
          { resource: "integrations", action: "update" },
        ]}
      >
        <OrganizationIntegrationSetupPage />
      </RequireAnyPermission>
    }
  />,
  <Route
    key="factory-settings-organization-integration-detail"
    path="organization/integrations/:integrationId"
    element={
      <RequirePermission resource="integrations" action="read">
        <OrganizationIntegrationDetailsPage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-organization-api-keys"
    path="organization/api-keys"
    element={
      <RequirePermission resource="api_keys" action="read">
        <FactoryOrganizationApiKeysPage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-organization-api-key-detail"
    path="organization/api-keys/:id"
    element={
      <RequirePermission resource="api_keys" action="read">
        <FactoryOrganizationApiKeyDetailPage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-organization-secrets"
    path="organization/secrets"
    element={
      <RequirePermission resource="secrets" action="read">
        <FactoryOrganizationSecretsPage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-organization-secret-detail"
    path="organization/secrets/:secretId"
    element={
      <RequirePermission resource="secrets" action="read">
        <FactoryOrganizationSecretDetailPage />
      </RequirePermission>
    }
  />,
  <Route
    key="factory-settings-organization-billing"
    path="organization/billing"
    element={
      <BillingProductSettingsRoute>
        <RequirePermission resource="org" action="read">
          <OrganizationSettingsBillingPage />
        </RequirePermission>
      </BillingProductSettingsRoute>
    }
  />,
  <Route key="factory-settings-organization-usage" path="organization/usage" element={<OrganizationUsageRedirect />} />,
  <Route
    key="factory-settings-organization-spending"
    path="organization/spending"
    element={
      <RequirePermission resource="org" action="read">
        <OrganizationSettingsWorkspaceUsagePage />
      </RequirePermission>
    }
  />,
  <Route key="factory-settings-legacy" path="*" element={<LegacyFactorySettingsRedirect />} />,
];
