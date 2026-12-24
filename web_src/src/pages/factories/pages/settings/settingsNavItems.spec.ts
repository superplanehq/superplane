import { describe, expect, it } from "bun:test";
import { render } from "@testing-library/react";
import { createElement } from "react";

import {
  FACTORY_SETTINGS_NAV_GROUPS,
  factorySettingsRouteFromPathname,
  filterFactorySettingsNavGroups,
  filterFactorySettingsNavGroupsByPermission,
  omitFactorySettingsBillingItem,
} from "./settingsNavItems";

describe("subscription settings icons", () => {
  it("gives Claude Code its own icon instead of reusing the Codex one", () => {
    const items = FACTORY_SETTINGS_NAV_GROUPS.flatMap((group) => group.items);
    const codex = items.find((item) => item.id === "account-codex-usage");
    const claude = items.find((item) => item.id === "account-claude-code");
    if (!codex || !claude) throw new Error("Missing subscription settings items");
    const codexLogo = render(createElement(codex.Icon)).container.querySelector("img")?.getAttribute("src");
    const claudeLogo = render(createElement(claude.Icon)).container.querySelector("img")?.getAttribute("src");
    expect(codexLogo).toBeTruthy();
    expect(claudeLogo).toBeTruthy();
    expect(claudeLogo).not.toBe(codexLogo);
  });
});

describe("factorySettingsRouteFromPathname", () => {
  it("reads a canonical scoped settings route", () => {
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/account/profile")?.id).toBe("account-profile");
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/account/notifications")?.id).toBe(
      "account-notifications",
    );
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/organization/api-keys")?.id).toBe(
      "organization-api-keys",
    );
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/workspace/models")?.id).toBe(
      "workspace-models",
    );
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/organization/model-status")?.id).toBe(
      "organization-model-status",
    );
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/workspace/superplane-mcp-server")?.id).toBe(
      "workspace-superplane-mcp-server",
    );
  });

  it("returns undefined for a non-canonical route", () => {
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/general")).toBeUndefined();
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/overview")).toBeUndefined();
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/account/linked-accounts")).toBeUndefined();
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/account/security")).toBeUndefined();
  });

  it("no longer resolves the removed workspace Automations settings page", () => {
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/workspace/automations")).toBeUndefined();
  });

  it("no longer resolves the removed workspace Agent settings page", () => {
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/workspace/agent")).toBeUndefined();
  });
});

describe("FACTORY_SETTINGS_NAV_GROUPS", () => {
  it("contains only the approved settings in display order", () => {
    expect(FACTORY_SETTINGS_NAV_GROUPS.map((group) => group.label)).toEqual([
      "Account",
      "Subscriptions",
      "Workspace",
      "Organization",
    ]);
    expect(FACTORY_SETTINGS_NAV_GROUPS.flatMap((group) => group.items.map((item) => item.label))).toEqual([
      "Account",
      "Notifications",
      "Codex",
      "Claude Code",
      "Grok Build",
      "General",
      "Models",
      "MCP Server",
      "Webhooks",
      "Usage",
      "General",
      "Members",
      "Single Sign-On",
      "Fleets",
      "Integrations",
      "Model status",
      "API keys",
      "Secrets",
      "Billing",
      "Spending",
    ]);
  });
});

describe("Subscriptions group", () => {
  it("sits below Account and keeps the provider URLs", () => {
    expect(FACTORY_SETTINGS_NAV_GROUPS.map((group) => group.id).slice(0, 2)).toEqual(["account", "subscriptions"]);
    const subscriptions = FACTORY_SETTINGS_NAV_GROUPS.find((group) => group.id === "subscriptions");
    expect(subscriptions?.items.map((item) => `${item.scope}/${item.section}`)).toEqual([
      "account/codex-usage",
      "account/claude-code",
      "account/cursor",
    ]);
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/account/codex-usage")?.id).toBe(
      "account-codex-usage",
    );
    expect(factorySettingsRouteFromPathname("/org/workspaces/RF/settings/account/cursor")?.id).toBe("account-cursor");
  });
});

describe("filterFactorySettingsNavGroups", () => {
  it("returns the full list when the query is empty or whitespace", () => {
    expect(filterFactorySettingsNavGroups(FACTORY_SETTINGS_NAV_GROUPS, "")).toEqual(FACTORY_SETTINGS_NAV_GROUPS);
    expect(filterFactorySettingsNavGroups(FACTORY_SETTINGS_NAV_GROUPS, "   ")).toEqual(FACTORY_SETTINGS_NAV_GROUPS);
  });

  it("keeps items whose label matches the query", () => {
    const filtered = filterFactorySettingsNavGroups(FACTORY_SETTINGS_NAV_GROUPS, "notif");
    expect(filtered.map((group) => group.id)).toEqual(["account"]);
    expect(filtered[0]?.items.map((item) => item.id)).toEqual(["account-notifications"]);
  });

  it("matches security keywords on the combined Account page", () => {
    const filtered = filterFactorySettingsNavGroups(FACTORY_SETTINGS_NAV_GROUPS, "secur");
    expect(filtered.map((group) => group.id)).toEqual(["account"]);
    expect(filtered[0]?.items.map((item) => item.id)).toEqual(["account-profile"]);
  });

  it("keeps every item in a group when the group label matches", () => {
    const filtered = filterFactorySettingsNavGroups(FACTORY_SETTINGS_NAV_GROUPS, "workspace");
    const workspaceGroup = filtered.find((group) => group.id === "workspace");
    expect(workspaceGroup?.items.map((item) => item.id)).toEqual([
      "workspace-general",
      "workspace-models",
      "workspace-superplane-mcp-server",
      "workspace-webhooks",
      "workspace-usage",
    ]);
  });

  it("matches keyword aliases such as billing", () => {
    const filtered = filterFactorySettingsNavGroups(FACTORY_SETTINGS_NAV_GROUPS, "billing");
    expect(filtered.flatMap((group) => group.items.map((item) => item.id))).toEqual(["organization-billing"]);
  });

  it("drops groups that have no matching items", () => {
    const filtered = filterFactorySettingsNavGroups(FACTORY_SETTINGS_NAV_GROUPS, "programmatic access");
    expect(filtered.map((group) => group.id)).toEqual(["organization"]);
    expect(filtered[0]?.items.map((item) => item.id)).toEqual(["organization-api-keys"]);
  });

  it("returns an empty list when nothing matches", () => {
    expect(filterFactorySettingsNavGroups(FACTORY_SETTINGS_NAV_GROUPS, "zzzz-no-match")).toEqual([]);
  });

  it("matches in-page field labels such as workspace key", () => {
    const filtered = filterFactorySettingsNavGroups(FACTORY_SETTINGS_NAV_GROUPS, "workspace key");
    expect(filtered.map((group) => group.id)).toEqual(["workspace"]);
    expect(filtered[0]?.items.map((item) => item.id)).toEqual(["workspace-general"]);
  });

  it("matches in-page phrases when query words appear in any order", () => {
    const filtered = filterFactorySettingsNavGroups(FACTORY_SETTINGS_NAV_GROUPS, "key workspace");
    expect(filtered.flatMap((group) => group.items.map((item) => item.id))).toContain("workspace-general");
  });
});

describe("filterFactorySettingsNavGroupsByPermission", () => {
  it("keeps every item while permissions are loading", () => {
    const filtered = filterFactorySettingsNavGroupsByPermission(FACTORY_SETTINGS_NAV_GROUPS, () => false, true);
    expect(filtered).toEqual(FACTORY_SETTINGS_NAV_GROUPS);
  });

  it("shows only Usage in the workspace group without factories.update", () => {
    const filtered = filterFactorySettingsNavGroupsByPermission(
      FACTORY_SETTINGS_NAV_GROUPS,
      (resource, action) => resource === "org" && action === "read",
      false,
    );
    expect(filtered.map((group) => group.id)).toEqual(["account", "subscriptions", "workspace", "organization"]);
    expect(filtered.find((group) => group.id === "workspace")?.items.map((item) => item.id)).toEqual([
      "workspace-usage",
    ]);
    expect(filtered.find((group) => group.id === "organization")?.items.map((item) => item.id)).toEqual([
      "organization-general",
      "organization-fleets",
      "organization-model-status",
      "organization-billing",
      "organization-spending",
    ]);
  });
});

describe("omitFactorySettingsBillingItem", () => {
  it("drops Billing and keeps Spending and Usage", () => {
    const filtered = omitFactorySettingsBillingItem(FACTORY_SETTINGS_NAV_GROUPS);
    const labels = filtered.flatMap((group) => group.items.map((item) => item.label));
    expect(labels).not.toContain("Billing");
    expect(labels).toContain("Spending");
    expect(labels).toContain("Usage");
    expect(labels).toContain("General");
  });
});
