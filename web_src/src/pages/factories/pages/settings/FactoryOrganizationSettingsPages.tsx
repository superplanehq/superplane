import { Link, useParams } from "react-router";
import { useAccount } from "@/contexts/useAccount";
import { usePermissions } from "@/contexts/usePermissions";
import { Button } from "@/components/ui/button";

import { Members } from "@/pages/organization/settings/Members";
import { OrganizationFleets, OrganizationFleetDetails } from "@/pages/organization/settings/fleets/OrganizationFleets";
import { factorySettingsSectionPath } from "../../lib/factoryPagePaths";

import { FactorySettingsApiKeysPage } from "./FactorySettingsApiKeysPage";
import { FactorySettingsPageFrame } from "./FactorySettingsCard";
import { FactorySettingsOrganizationLLMModelsPage } from "./FactorySettingsOrganizationLLMModelsPage";
import { FactorySettingsOrganizationModelStatusPage } from "./FactorySettingsOrganizationModelStatusPage";
import { FactorySettingsSecretsPage } from "./FactorySettingsSecretsPage";

function useOrganizationId() {
  const { organizationId = "" } = useParams<{ organizationId: string }>();
  return organizationId;
}

export function FactoryOrganizationMembersPage() {
  const organizationId = useOrganizationId();
  const { account } = useAccount();
  const { hasPermission } = usePermissions();
  const features = account?.license?.features ?? [];
  return (
    <FactorySettingsPageFrame
      title="Members"
      subtitle="Invite people and manage organization access."
      actions={
        <>
          {features.includes("groups") && hasPermission("groups", "read") && (
            <Button variant="outline" size="sm" asChild>
              <Link to={`/${organizationId}/settings/groups`}>Groups</Link>
            </Button>
          )}
          {features.includes("custom_roles") && hasPermission("roles", "read") && (
            <Button variant="outline" size="sm" asChild>
              <Link to={`/${organizationId}/settings/roles`}>Roles</Link>
            </Button>
          )}
        </>
      }
    >
      <Members organizationId={organizationId} />
    </FactorySettingsPageFrame>
  );
}

export function FactoryOrganizationFleetsPage({ detail = "catalog" }: { detail?: "catalog" | "fleet" }) {
  const { organizationId = "", factoryKey = "" } = useParams();
  const basePath = factorySettingsSectionPath(organizationId, factoryKey, "organization", "fleets");
  if (detail === "catalog")
    return (
      <OrganizationFleets
        key={organizationId}
        organizationId={organizationId}
        basePath={basePath}
        renderPage={(content, actions) => (
          <FactorySettingsPageFrame
            title="Fleets"
            subtitle="Manage organization fleets and directly connected runners."
            actions={actions}
          >
            {content}
          </FactorySettingsPageFrame>
        )}
      />
    );
  return (
    <FactorySettingsPageFrame title="Fleets" subtitle="Manage organization fleets and directly connected runners.">
      <OrganizationFleetDetails organizationId={organizationId} basePath={basePath} />
    </FactorySettingsPageFrame>
  );
}

export function FactoryOrganizationApiKeysPage() {
  return <FactorySettingsApiKeysPage />;
}

export function FactoryOrganizationApiKeyDetailPage() {
  return <FactorySettingsApiKeysPage />;
}

export function FactoryOrganizationSecretsPage() {
  return <FactorySettingsSecretsPage />;
}

export function FactoryOrganizationSecretDetailPage() {
  return <FactorySettingsSecretsPage />;
}

export function FactoryOrganizationLLMModelsPage() {
  return <FactorySettingsOrganizationLLMModelsPage />;
}

export function FactoryOrganizationModelStatusPage() {
  return <FactorySettingsOrganizationModelStatusPage />;
}
