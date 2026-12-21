import { describe, expect, it } from "bun:test";

import { FACTORY_SETTINGS_NAV_GROUPS } from "./settingsNavItems";
import {
  buildFactorySettingsSearchIndex,
  factorySettingsIntegrationSearchEntries,
  factorySettingsSearchResultPath,
  searchFactorySettings,
} from "./settingsSearch";

const index = buildFactorySettingsSearchIndex({
  navGroups: FACTORY_SETTINGS_NAV_GROUPS,
  integrations: [
    { name: "claude", label: "Claude", description: "Use Claude models in workflows" },
    { name: "github", label: "GitHub", description: "Connect repositories" },
  ],
});

describe("searchFactorySettings", () => {
  it("returns Claude under Organization Integrations", () => {
    const results = searchFactorySettings(index, "claude");
    expect(results[0]?.title).toBe("Claude");
    expect(results[0]?.breadcrumb).toEqual(["Organization", "Integrations"]);
    expect(results[0]?.anchor).toBe("integration-claude");
    expect(results[0]?.section).toBe("integrations");
  });

  it("ranks Grok Build account settings first for a Grok Build query", () => {
    const [firstResult] = searchFactorySettings(index, "Grok Build");
    expect(firstResult).toMatchObject({ title: "Grok Build", scope: "account", section: "cursor" });
  });

  it("finds the Cursor integration for a Cursor query", () => {
    const results = searchFactorySettings(index, "Cursor");
    expect(results[0]).toMatchObject({
      title: "Cursor",
      scope: "organization",
      section: "integrations",
      anchor: "integration-cursor",
    });
    expect(results.map((result) => result.title)).not.toContain("Grok Build");
  });

  it("lists the provider pages under Subscriptions", () => {
    const results = searchFactorySettings(index, "subscriptions");
    const pages = results.filter((result) => result.breadcrumb[0] === "Subscriptions");
    expect(pages.map((result) => `${result.scope}/${result.section}`).sort()).toEqual([
      "account/claude-code",
      "account/codex-usage",
      "account/cursor",
    ]);
  });

  it("returns Models under Workspace for your keys", () => {
    const results = searchFactorySettings(index, "your keys");
    expect(
      results.some(
        (result) => result.title === "Models" && result.scope === "workspace" && result.section === "models",
      ),
    ).toBe(true);
  });

  it("returns Model status under Organization for availability", () => {
    const results = searchFactorySettings(index, "availability");
    expect(results.some((result) => result.title === "Model status" && result.section === "model-status")).toBe(true);
  });

  it("returns Billing and not Spending for a billing query", () => {
    const titles = searchFactorySettings(index, "billing").map((result) => result.title);
    expect(titles).toEqual(["Billing", "Hosted credit", "Invoices"]);
  });

  it("returns the Invoices card for an invoices query", () => {
    const results = searchFactorySettings(index, "invoices");
    expect(results[0]?.title).toBe("Invoices");
    expect(results[0]?.anchor).toBe("billing-polar-invoices");
    expect(results.map((result) => result.title)).not.toContain("Billing");
  });

  it("returns the Hosted credit card for a hosted credit query", () => {
    const results = searchFactorySettings(index, "hosted credit");
    expect(results[0]?.title).toBe("Hosted credit");
    expect(results[0]?.anchor).toBe("billing-credit-balance");
  });

  it("returns Workspace key under Workspace General", () => {
    const results = searchFactorySettings(index, "workspace key");
    expect(results[0]?.title).toBe("Workspace key");
    expect(results[0]?.breadcrumb).toEqual(["Workspace", "General"]);
    expect(results[0]?.anchor).toBe("factory-settings-key");
  });

  it("returns an empty list for a miss", () => {
    expect(searchFactorySettings(index, "zzzz-no-match")).toEqual([]);
  });

  it("indexes known providers like Claude even without a live catalog response", () => {
    const withoutCatalog = buildFactorySettingsSearchIndex({ navGroups: FACTORY_SETTINGS_NAV_GROUPS });
    const results = searchFactorySettings(withoutCatalog, "claude");
    expect(results[0]?.title).toBe("Claude");
    expect(results[0]?.anchor).toBe("integration-claude");
  });

  it("keeps the specific Identity hit and drops the Profile page hit for email", () => {
    const results = searchFactorySettings(index, "email");
    const titles = results.map((result) => result.title);
    expect(titles).toContain("Identity");
    expect(titles).not.toContain("Account");
    expect(results.find((result) => result.title === "Identity")?.breadcrumb).toEqual(["Account"]);
  });

  it("keeps the Security heading and Sign in methods when the query matches the page title", () => {
    const titles = searchFactorySettings(index, "secur").map((result) => result.title);
    expect(titles).toContain("Security");
    expect(titles).toContain("Sign in methods");
  });

  it("sends a velocity query to Associated accounts", () => {
    const results = searchFactorySettings(index, "velocity");
    expect(results.some((result) => result.title === "Associated accounts")).toBe(true);
    expect(results.map((result) => result.title)).not.toContain("GitHub for Velocity");
  });
});

describe("factorySettingsIntegrationSearchEntries", () => {
  it("builds an anchor per provider", () => {
    expect(factorySettingsIntegrationSearchEntries([{ name: "claude", label: "Claude" }])).toEqual([
      expect.objectContaining({
        id: "integration:claude",
        title: "Claude",
        anchor: "integration-claude",
      }),
    ]);
  });
});

describe("factorySettingsSearchResultPath", () => {
  it("appends the section query when an anchor exists", () => {
    const result = searchFactorySettings(index, "claude")[0]!;
    expect(
      factorySettingsSearchResultPath("org", "RF", result, (_o, _f, scope, section) => `/settings/${scope}/${section}`),
    ).toBe("/settings/organization/integrations?section=integration-claude");
  });
});
