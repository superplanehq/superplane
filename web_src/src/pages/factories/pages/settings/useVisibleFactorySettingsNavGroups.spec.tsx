import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { meListCodexUsage } from "@/api-client";
import { useVisibleFactorySettingsNavGroups } from "./useVisibleFactorySettingsNavGroups";
import { buildFactorySettingsSearchIndex, searchFactorySettings } from "./settingsSearch";

let claudeEnabled = false;
let hosted = true;
let modelStatusEnabled = false;
let cursorEnabled = false;
let canReadFactories = true;
let connectionStatus = "ready";

vi.mock("@/api-client", () => ({
  meListCodexUsage: vi.fn(),
  meDescribeClaudeConnection: async () => ({ data: { connection: { status: connectionStatus } } }),
  meDescribeCodexConnection: async () => ({ data: { connection: { status: connectionStatus } } }),
  meDescribeCursorConnection: async () => ({ data: { connection: { status: connectionStatus } } }),
}));
vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({
    currentUserId: "member-1",
    hasPermission: (resource: string, action: string) =>
      resource !== "factories" || action !== "read" || canReadFactories,
    isLoading: false,
  }),
}));
vi.mock("@/hooks/useOrganizationWorkspaceUsage", () => ({
  useOrganizationWorkspaceUsage: () => ({
    isSuccess: true,
    data: hosted ? { defaultHostedProvider: "anthropic", defaultHostedModel: "claude-sonnet-4-6" } : {},
  }),
}));
vi.mock("@/hooks/useExperimentalFeature", () => ({
  useExperimentalFeature: () => ({
    has: (id: string) => {
      if (id === "claude_code_byos") return claudeEnabled;
      if (id === "model_status") return modelStatusEnabled;
      if (id === "cursor") return cursorEnabled;
      return true;
    },
    isLoading: false,
    organizationReady: true,
  }),
}));
vi.mock("@/hooks/useBillingProductEnabled", () => ({ useBillingProductEnabled: () => true }));
vi.mock("@/hooks/useSupportSession", () => ({ useIsSupportSession: () => false }));
vi.mock("@/hooks/useOrganizationFleetManagement", () => ({
  useOrganizationFleetAccess: () => ({ showNavigation: true }),
}));

function SettingsNavigation({ query = "" }: { query?: string }) {
  const { navGroups, searchableGroups } = useVisibleFactorySettingsNavGroups("org-1", "factory-1");
  const results = searchFactorySettings(buildFactorySettingsSearchIndex({ navGroups: searchableGroups }), query);
  return (
    <nav>
      {navGroups.flatMap((group) =>
        group.items.map((item) => (
          <a key={item.id} href={`/${item.scope}/${item.section}`} data-group={group.id}>
            {item.label}
          </a>
        )),
      )}
      {results.map((result) => (
        <span key={result.id} data-testid="search-result">
          {result.title}
        </span>
      ))}
    </nav>
  );
}

beforeEach(() => {
  connectionStatus = "ready";
  hosted = true;
  claudeEnabled = false;
  cursorEnabled = false;
});

describe("Codex navigation", () => {
  it("shows a connected Codex subscription without loading usage", async () => {
    const client = new QueryClient();
    render(
      <QueryClientProvider client={client}>
        <SettingsNavigation />
      </QueryClientProvider>,
    );
    expect(await screen.findByRole("link", { name: "Codex" })).toHaveAttribute("href", "/account/codex-usage");
    expect(meListCodexUsage).not.toHaveBeenCalled();
  });
});

it.each([
  { hosted: true, optIn: true, visible: true },
  { hosted: true, optIn: false, visible: false },
  { hosted: false, optIn: false, visible: true },
])("shows Claude account navigation with hosted=$hosted and opt-in=$optIn", async (scenario) => {
  hosted = scenario.hosted;
  claudeEnabled = scenario.optIn;
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SettingsNavigation query="Claude Code" />
    </QueryClientProvider>,
  );
  await waitFor(() => expect(!!screen.queryByRole("link", { name: "Claude Code" })).toBe(scenario.visible));
  expect(screen.queryAllByTestId("search-result").some((result) => result.textContent === "Claude Code")).toBe(
    scenario.visible,
  );
  expect(await screen.findByRole("link", { name: "Codex" })).toBeInTheDocument();
});

describe("Subscriptions group", () => {
  it("keeps Codex in Subscriptions when feature and access rules hide the other pages", async () => {
    hosted = true;
    claudeEnabled = false;
    cursorEnabled = false;
    const view = render(
      <QueryClientProvider client={new QueryClient()}>
        <SettingsNavigation />
      </QueryClientProvider>,
    );
    expect(await screen.findByRole("link", { name: "Codex" })).toHaveAttribute("data-group", "subscriptions");
    expect(screen.queryByRole("link", { name: "Cursor" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Claude Code" })).not.toBeInTheDocument();
    view.unmount();
  });
});

it("lists connected Codex, Claude Code, and Cursor in order under Subscriptions", async () => {
  hosted = true;
  claudeEnabled = true;
  cursorEnabled = true;
  const view = render(
    <QueryClientProvider client={new QueryClient()}>
      <SettingsNavigation />
    </QueryClientProvider>,
  );
  await waitFor(() => {
    const links = screen.getAllByRole("link").filter((link) => link.getAttribute("data-group") === "subscriptions");
    expect(links.map((link) => link.textContent)).toEqual(["Codex", "Claude Code", "Cursor"]);
  });
  view.unmount();
  claudeEnabled = false;
  cursorEnabled = false;
});

describe("Model status discovery", () => {
  for (const enabled of [false, true]) {
    it(`${enabled ? "shows" : "hides"} navigation and keyword search when the feature is ${enabled ? "enabled" : "disabled"}`, () => {
      modelStatusEnabled = enabled;
      const view = render(
        <QueryClientProvider client={new QueryClient()}>
          <SettingsNavigation query="availability" />
        </QueryClientProvider>,
      );
      expect(screen.queryByRole("link", { name: "Model status" }) !== null).toBe(enabled);
      expect(screen.queryAllByTestId("search-result").some((result) => result.textContent === "Model status")).toBe(
        enabled,
      );
      view.unmount();
      modelStatusEnabled = false;
    });
  }
});

describe("Workspace webhook discovery", () => {
  for (const permitted of [false, true]) {
    it(`${permitted ? "shows" : "hides"} webhook navigation by read permission without optional features`, () => {
      canReadFactories = permitted;
      const view = render(
        <QueryClientProvider client={new QueryClient()}>
          <SettingsNavigation />
        </QueryClientProvider>,
      );
      expect(screen.queryByRole("link", { name: "Webhooks" }) !== null).toBe(permitted);
      view.unmount();
      canReadFactories = true;
    });
  }
});

describe("Cursor discovery", () => {
  for (const enabled of [false, true]) {
    it(`${enabled ? "shows" : "hides"} connected Cursor navigation and search when the feature is ${enabled ? "enabled" : "disabled"}`, async () => {
      cursorEnabled = enabled;
      const view = render(
        <QueryClientProvider client={new QueryClient()}>
          <SettingsNavigation query="personal connection" />
        </QueryClientProvider>,
      );
      await waitFor(() => expect(screen.queryByRole("link", { name: "Cursor" }) !== null).toBe(enabled));
      expect(screen.queryAllByTestId("search-result").some((result) => result.textContent === "Cursor")).toBe(enabled);
      view.unmount();
      cursorEnabled = false;
    });
  }

  it("hides disconnected subscriptions from navigation and keeps their pages searchable", async () => {
    connectionStatus = "disconnected";
    claudeEnabled = true;
    cursorEnabled = true;
    const client = new QueryClient();
    render(
      <QueryClientProvider client={client}>
        <SettingsNavigation query="Cursor" />
      </QueryClientProvider>,
    );
    await waitFor(() => expect(client.getQueryData(["cursor-connection", "org-1", "member-1"])).toBeDefined());
    expect(screen.getAllByRole("link").some((link) => link.getAttribute("data-group") === "subscriptions")).toBe(false);
    expect(screen.getAllByTestId("search-result").some((result) => result.textContent === "Cursor")).toBe(true);
  });
});
