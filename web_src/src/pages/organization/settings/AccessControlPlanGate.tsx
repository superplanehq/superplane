import type { ReactNode } from "react";
import { useAccount } from "@/contexts/useAccount";
import { usePermissions } from "@/contexts/usePermissions";
import { useOrganization } from "@/hooks/useOrganizationData";
import { useSettingPlanAccess } from "@/hooks/useSettingPlanAccess";
import { hasOrganizationEnterpriseFeature } from "@/lib/license";
import { TeamUpgradeAction } from "./TeamUpgradeAction";

const accessSettings = {
  custom_roles: { resource: "roles", name: "custom roles", create: "Create role", path: "create-role" },
  groups: { resource: "groups", name: "user groups", create: "Create group", path: "create-group" },
};

export function AccessControlPlanGate({
  organizationId,
  feature,
  action = "create",
  label,
  children,
}: {
  organizationId: string;
  feature: "custom_roles" | "groups";
  action?: "create" | "update";
  label?: string;
  children: ReactNode;
}) {
  const { account } = useAccount();
  const { canAct } = usePermissions();
  const plan = useSettingPlanAccess(organizationId, feature);
  const setting = accessSettings[feature];
  const permitted = canAct(setting.resource, action);
  const license = account?.license;
  const canOffer = permitted && license?.edition === "enterprise" && license.features.includes(feature);
  const organization = useOrganization(organizationId, canOffer);
  if (!canOffer) return children;
  if (hasOrganizationEnterpriseFeature(organization.data, feature)) return children;
  if (plan.loading || organization.isPending) return <span role="status">Checking access…</span>;
  if (!plan.restricted) return children;
  if (!organization.data) return <p role="alert">Could not check organization access. Reload the page to try again.</p>;

  return (
    <TeamUpgradeAction
      organizationId={organizationId}
      feature={feature}
      label={label ?? setting.create}
      returnPath={action === "create" ? `/${organizationId}/settings/${setting.path}` : undefined}
      fallback={<p>Your plan does not include {setting.name}.</p>}
    />
  );
}
