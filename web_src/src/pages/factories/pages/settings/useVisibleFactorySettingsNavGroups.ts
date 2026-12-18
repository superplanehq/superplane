import { useContext } from "react";
import { AccountContext } from "@/contexts/accountContextState";
import { useCursorSubscriptionAccess } from "@/hooks/useCursorSubscriptionAccess";
import { useCursorStatus } from "@/hooks/useCursorConnection";
import { usePermissions } from "@/contexts/usePermissions";
import { useExperimentalFeature } from "@/hooks/useExperimentalFeature";
import { useClaudeSubscriptionAccess } from "@/hooks/useClaudeSubscriptionAccess";
import { useBillingProductEnabled } from "@/hooks/useBillingProductEnabled";
import { useOrganizationFleetAccess } from "@/hooks/useOrganizationFleetManagement";
import { FEATURE_MODEL_STATUS, FEATURE_SUPERPLANE_MCP_SERVER } from "@/lib/experimentalFeatures";

import {
  type FactorySettingsNavGroup,
  filterFactorySettingsNavGroupsByPermission,
  omitFactorySettingsBillingItem,
} from "./settingsNavItems";
import { useFactorySettingsNavGroups } from "./useFactorySettingsNavGroups";

/** Nav item id for the SuperPlane MCP Server (inbound MCP clients). */
const WORKSPACE_SUPERPLANE_MCP_SERVER_NAV_ITEM_ID = "workspace-superplane-mcp-server";

/**
 * Drops nav items whose experimental features are absent, and skips any group
 * left with no items. The source groups stay static so other consumers
 * (e.g. route lookups) keep seeing the full, approved list.
 */
function visibleFactorySettingsNavGroups(
  groups: FactorySettingsNavGroup[],
  hasExperimentalFeature: (featureId: string) => boolean,
  claudeAvailable: boolean,
  cursorAvailable: boolean,
): FactorySettingsNavGroup[] {
  const hiddenNavItemIds = new Set<string>();
  if (!cursorAvailable) {
    hiddenNavItemIds.add("account-cursor");
  }
  if (!hasExperimentalFeature(FEATURE_SUPERPLANE_MCP_SERVER)) {
    hiddenNavItemIds.add(WORKSPACE_SUPERPLANE_MCP_SERVER_NAV_ITEM_ID);
  }
  if (!hasExperimentalFeature(FEATURE_MODEL_STATUS)) {
    hiddenNavItemIds.add("organization-model-status");
  }
  if (!claudeAvailable) hiddenNavItemIds.add("account-claude-code");
  if (hiddenNavItemIds.size === 0) {
    return groups;
  }

  return groups
    .map((group) => ({
      ...group,
      items: group.items.filter((item) => !hiddenNavItemIds.has(item.id)),
    }))
    .filter((group) => group.items.length > 0);
}

/**
 * Settings nav groups the current user can open: permission-gated items are
 * removed, then items with unavailable experimental features.
 */
export function useVisibleFactorySettingsNavGroups(organizationId: string): FactorySettingsNavGroup[] {
  const settingsNavGroups = useFactorySettingsNavGroups();
  const { currentUserId, hasPermission, isLoading: permissionsLoading } = usePermissions();
  const { has: hasExperimentalFeature, organizationReady } = useExperimentalFeature(organizationId);
  const account = useContext(AccountContext)?.account;
  const cursorAccess = useCursorSubscriptionAccess(organizationId);
  // After rollback a member must still be able to find and remove a personal connection.
  const checkCleanup = Boolean(
    account &&
      !account.support_session?.active &&
      organizationReady &&
      !cursorAccess.isLoading &&
      !cursorAccess.enabled,
  );
  const cursor = useCursorStatus(organizationId, currentUserId ?? "", checkCleanup, "navigation");
  const cursorCleanup = checkCleanup && Boolean(cursor.data?.status && cursor.data.status !== "disconnected");
  const claude = useClaudeSubscriptionAccess(organizationId);
  const billingProductEnabled = useBillingProductEnabled();
  const fleetAccess = useOrganizationFleetAccess(organizationId);
  const permitted = filterFactorySettingsNavGroupsByPermission(settingsNavGroups, hasPermission, permissionsLoading);
  const featureVisible = visibleFactorySettingsNavGroups(
    permitted,
    hasExperimentalFeature,
    claude.enabled === true,
    cursorAccess.enabled === true || cursorCleanup,
  );
  const visible = fleetAccess.showNavigation
    ? featureVisible
    : featureVisible
        .map((group) => ({
          ...group,
          items: group.items.filter((item) => item.id !== "organization-fleets"),
        }))
        .filter((group) => group.items.length > 0);
  if (billingProductEnabled) {
    return visible;
  }
  return omitFactorySettingsBillingItem(visible);
}
