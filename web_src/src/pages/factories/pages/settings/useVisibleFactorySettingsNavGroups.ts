import { usePermissions } from "@/contexts/usePermissions";
import { useExperimentalFeature } from "@/hooks/useExperimentalFeature";
import { useClaudeSubscriptionAccess } from "@/hooks/useClaudeSubscriptionAccess";
import { useBillingProductEnabled } from "@/hooks/useBillingProductEnabled";
import { useOrganizationFleetAccess } from "@/hooks/useOrganizationFleetManagement";
import { useCursorConnection } from "@/hooks/useCursorConnection";
import { useIsSupportSession } from "@/hooks/useSupportSession";
import { FEATURE_CURSOR, FEATURE_MODEL_STATUS, FEATURE_SUPERPLANE_MCP_SERVER } from "@/lib/experimentalFeatures";
import { subscriptionUsageVisible } from "@/lib/subscriptionUsage";

import { claudeConnectionReady, useClaudeConnection } from "../../claude/useClaudeConnection";
import { codexSubscriptionReady, useFactoryCodexConnection } from "../onboarding/useFactoryCodexConnection";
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
): FactorySettingsNavGroup[] {
  const hiddenNavItemIds = new Set<string>();
  if (!hasExperimentalFeature(FEATURE_CURSOR)) {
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
export function useVisibleFactorySettingsNavGroups(organizationId: string, factoryId: string) {
  const settingsNavGroups = useFactorySettingsNavGroups();
  const { currentUserId, hasPermission, isLoading: permissionsLoading } = usePermissions();
  const { has: hasExperimentalFeature } = useExperimentalFeature(organizationId);
  const claude = useClaudeSubscriptionAccess(organizationId);
  const supportSession = useIsSupportSession();
  const claudeConnection = useClaudeConnection(organizationId, claude.enabled === true).query;
  const codexConnection = useFactoryCodexConnection(organizationId, factoryId, true, false).query;
  const cursorEnabled = hasExperimentalFeature(FEATURE_CURSOR) && !supportSession;
  const cursorConnection = useCursorConnection(organizationId, currentUserId ?? "", cursorEnabled).query;
  const billingProductEnabled = useBillingProductEnabled();
  const fleetAccess = useOrganizationFleetAccess(organizationId);
  const permitted = filterFactorySettingsNavGroupsByPermission(settingsNavGroups, hasPermission, permissionsLoading);
  const featureVisible = visibleFactorySettingsNavGroups(permitted, hasExperimentalFeature, claude.enabled === true);
  const visible = fleetAccess.showNavigation
    ? featureVisible
    : featureVisible
        .map((group) => ({
          ...group,
          items: group.items.filter((item) => item.id !== "organization-fleets"),
        }))
        .filter((group) => group.items.length > 0);
  // Keep connection pages searchable so users can make or restore a connection.
  const searchableGroups = billingProductEnabled ? visible : omitFactorySettingsBillingItem(visible);
  const connectedSubscriptionIds = new Set<string>();
  if (subscriptionUsageVisible(claudeConnection, claudeConnectionReady(claudeConnection.data))) {
    connectedSubscriptionIds.add("account-claude-code");
  }
  if (
    subscriptionUsageVisible(
      codexConnection,
      codexSubscriptionReady(codexConnection.data) && codexConnection.data?.eligible !== false,
    )
  ) {
    connectedSubscriptionIds.add("account-codex-usage");
  }
  if (cursorEnabled && subscriptionUsageVisible(cursorConnection, cursorConnection.data?.status === "ready")) {
    connectedSubscriptionIds.add("account-cursor");
  }
  const navGroups = searchableGroups
    .map((group) =>
      group.id === "subscriptions"
        ? { ...group, items: group.items.filter((item) => connectedSubscriptionIds.has(item.id)) }
        : group,
    )
    .filter((group) => group.items.length > 0);
  return { navGroups, searchableGroups };
}
