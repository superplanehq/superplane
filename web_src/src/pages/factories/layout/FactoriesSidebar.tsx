import type { FactoriesFactory } from "@/api-client";
import { useAccount } from "@/contexts/useAccount";
import { usePermissions } from "@/contexts/usePermissions";
import { useExperimentalFeature } from "@/hooks/useExperimentalFeature";
import { FEATURE_FACTORY_METRICS } from "@/lib/experimentalFeatures";
import { useOrganization } from "@/hooks/useOrganizationData";
import { useBillingProductEnabled } from "@/hooks/useBillingProductEnabled";
import { useOrganizationBilling } from "@/hooks/useOrganizationBilling";
import { useOrganizationWorkspaceUsage } from "@/hooks/useOrganizationWorkspaceUsage";
import { useNavigate } from "react-router";
import { newFactoryPath } from "../lib/factoryPagePaths";
import { organizationPlanLabel } from "../lib/hostedCreditEmpty";
import { FactoriesSidebarNav } from "./FactoriesSidebarNav";
import { isWorkspaceAgentNavVisible } from "./factoriesRail";
import { SidebarSubscriptionUsage } from "./SidebarSubscriptionUsage";
import { SidebarUserMenu } from "./SidebarUserMenu";
import { WorkspaceSwitcher } from "./WorkspaceSwitcher";

const factoriesSidebarClassName =
  "relative flex h-screen w-[var(--workspace-navigation-width)] shrink-0 flex-col items-center border-r border-sidebar-border bg-sidebar text-sidebar-foreground";

interface FactoriesSidebarProps {
  organizationId: string;
  factoryKey: string;
  factory: FactoriesFactory;
  factories: FactoriesFactory[];
}

function useSidebarPlanLabel(organizationId: string) {
  const { data: usage } = useOrganizationWorkspaceUsage(organizationId);
  const { data: billing } = useOrganizationBilling(organizationId);
  const billingProductEnabled = useBillingProductEnabled();
  if (!billingProductEnabled) return undefined;

  return organizationPlanLabel({
    purchasedCreditCents: usage?.purchasedCreditCents,
    welcomeCreditExpiresAt: usage?.welcomeCreditExpiresAt,
    plan: billing?.plan,
    planName: billing?.planName,
    planCategory: billing?.planCategory,
    trialEndsAt: billing?.trialEndsAt,
  });
}

/**
 * Icon rail shared by the workspace shell and workspace settings.
 * Workspace settings open from the switcher.
 */
export function FactoriesSidebar({ organizationId, factoryKey, factory, factories }: FactoriesSidebarProps) {
  const navigate = useNavigate();
  const { account } = useAccount();
  const { canAct, hasPermission, isLoading: permissionsLoading } = usePermissions();
  const { data: organization } = useOrganization(organizationId);
  const { has } = useExperimentalFeature(organizationId);
  const showMetrics = has(FEATURE_FACTORY_METRICS) && !permissionsLoading && hasPermission("work_orders", "read");
  const planLabel = useSidebarPlanLabel(organizationId);

  return (
    <aside className={factoriesSidebarClassName} data-testid="factories-sidebar">
      <WorkspaceSwitcher
        organizationId={organizationId}
        factory={factory}
        factories={factories}
        canCreateFactory={canAct("factories", "create")}
        canOpenSettings={hasPermission("factories", "update")}
        permissionsLoading={permissionsLoading}
        onCreateFactory={() => navigate(newFactoryPath(organizationId))}
      />
      <FactoriesSidebarNav
        organizationId={organizationId}
        factoryKey={factoryKey}
        showMetrics={showMetrics}
        showAgent={isWorkspaceAgentNavVisible({
          permissionsLoading,
          canReadFactories: hasPermission("factories", "read"),
        })}
      />
      <div className="flex-1" />
      <SidebarSubscriptionUsage organizationId={organizationId} factoryId={factory.id ?? ""} factoryKey={factoryKey} />
      <SidebarUserMenu
        organizationId={organizationId}
        factoryKey={factoryKey}
        userName={account?.name ?? "You"}
        userAvatarUrl={account?.avatar_url}
        organizationName={organization?.metadata?.name || "Organization"}
        planLabel={planLabel}
      />
    </aside>
  );
}

/**
 * Same rail as the member workspace. The initials open workspace info only.
 * Only the board link is visible. A signed-in visitor still gets the user menu.
 */
export function PublicFactoriesSidebar({
  organizationId,
  factoryKey,
  workspaceName,
  account,
}: {
  organizationId: string;
  factoryKey: string;
  workspaceName: string;
  account: { name?: string; avatarUrl?: string | null } | null;
}) {
  const factory = { id: factoryKey, key: factoryKey, name: workspaceName } as FactoriesFactory;

  return (
    <aside className={factoriesSidebarClassName} data-testid="factories-sidebar">
      <WorkspaceSwitcher
        infoOnly
        organizationId={organizationId}
        factory={factory}
        factories={[factory]}
        canCreateFactory={false}
        canOpenSettings={false}
        permissionsLoading={false}
        onCreateFactory={() => undefined}
      />
      <FactoriesSidebarNav
        organizationId={organizationId}
        factoryKey={factoryKey}
        showAgent={false}
        showVelocity={false}
      />
      <div className="flex-1" />
      {account ? (
        <SidebarUserMenu
          visitor
          organizationId={organizationId}
          userName={account.name?.trim() || "You"}
          userAvatarUrl={account.avatarUrl}
          organizationName={account.name?.trim() || "You"}
        />
      ) : null}
    </aside>
  );
}
