import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";
import { useState } from "react";
import * as api from "@/api-client";
import { integrationKeys } from "@/hooks/useIntegrations";
import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";
import type { AutomationIntegrationBindings } from "../lib/customAutomationIntegrations";
import { AutomationIntegrationSettings } from "./AutomationIntegrationSettings";

const connection = (provider: string, name: string, state = "ready") => ({
  metadata: { id: name, name, integrationName: provider },
  status: { state },
});
const connections = [
  connection("github", "engineering-github"),
  connection("github", "platform-github"),
  connection("gitlab", "engineering-gitlab"),
  connection("jira", "engineering-jira"),
  connection("slack", "disconnected-slack", "error"),
  connection("openai", "model-provider"),
];
let query: QueryClient;
let readOnly = false;

vi.mock("@/ui/componentSidebar/integrationIcons", () => ({ IntegrationIcon: () => null }));

Element.prototype.scrollIntoView ??= () => undefined;

function setup(initialValue?: AutomationIntegrationBindings) {
  const onChange = vi.fn();
  function Form() {
    const [value, setValue] = useState(initialValue);
    return (
      <AutomationIntegrationSettings
        organizationId="org-1"
        value={value}
        onChange={(next) => {
          setValue(next);
          onChange(next);
        }}
      />
    );
  }
  render(
    <QueryClientProvider client={query}>
      <FactoriesLayoutContext.Provider
        value={{
          organizationId: "org-1",
          factoryId: "workspace",
          factoryKey: "DEMO",
          factory: null,
          factories: [],
          configurationSource: { enabled: readOnly },
          openCreateWorkOrder: vi.fn(),
        }}
      >
        <Form />
      </FactoriesLayoutContext.Provider>
    </QueryClientProvider>,
  );
  return { onChange, user: userEvent.setup() };
}

beforeEach(() => {
  query = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  query.setQueryData(integrationKeys.connected("org-1"), connections);
  readOnly = false;
});

afterEach(() => {
  query.clear();
  vi.restoreAllMocks();
});

describe("AutomationIntegrationSettings", () => {
  it("finds ready connections by provider and adds one using the keyboard", async () => {
    const { onChange, user } = setup();
    expect(screen.queryByText("engineering-github")).not.toBeInTheDocument();
    await user.click(screen.getByRole("combobox", { name: "Add integration" }));
    expect(screen.queryByRole("option", { name: /disconnected-slack|model-provider/ })).not.toBeInTheDocument();
    await user.type(screen.getByRole("combobox", { name: "Search connections" }), "GitLab");
    expect(screen.getAllByRole("option")).toHaveLength(1);
    await user.keyboard("{ArrowDown}{Enter}");
    expect(onChange).toHaveBeenLastCalledWith({ gitlab: { uses: "engineering-gitlab" } });
    expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
    expect(screen.getByText("engineering-gitlab")).toBeVisible();
  });

  it("replaces and removes a connection without changing other bindings", async () => {
    const { onChange, user } = setup({ github: { uses: "engineering-github" }, jira: { uses: "engineering-jira" } });
    await user.click(screen.getByRole("combobox", { name: "Change GitHub connection" }));
    expect(screen.queryByRole("option", { name: /engineering-jira/ })).not.toBeInTheDocument();
    await user.click(screen.getByRole("option", { name: /platform-github/ }));
    expect(onChange).toHaveBeenLastCalledWith({
      github: { uses: "platform-github" },
      jira: { uses: "engineering-jira" },
    });
    await user.click(screen.getByRole("combobox", { name: "Add integration" }));
    expect(screen.queryByRole("option", { name: /github|jira/i })).not.toBeInTheDocument();
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "Remove GitHub connection" }));
    expect(onChange).toHaveBeenLastCalledWith({ jira: { uses: "engineering-jira" } });
    await user.click(screen.getByRole("button", { name: "Remove Jira connection" }));
    expect(onChange).toHaveBeenLastCalledWith(undefined);
  });

  it.each([
    ["gitlab", "GitLab"],
    ["linear", "Linear"],
    ["sentry", "Sentry"],
    ["slack", "Slack"],
    ["pagerduty", "PagerDuty"],
  ] as const)(
    "keeps an unavailable %s binding until a ready organization connection is selected",
    async (provider, label) => {
      const selection = `engineering-${provider}`;
      const pending = `pending-${provider}`;
      const unavailable = `unavailable-${provider}`;
      query.setQueryData(integrationKeys.connected("org-1"), [
        connection(provider, selection),
        connection(provider, pending, "pending"),
        connection("github", "engineering-github"),
      ]);
      query.setQueryData(integrationKeys.connected("another-organization"), [connection(provider, "other-connection")]);
      const { onChange, user } = setup({ [provider]: { uses: unavailable }, github: { uses: "engineering-github" } });
      expect(screen.getByText(new RegExp(unavailable))).toBeVisible();
      expect(onChange).not.toHaveBeenCalled();
      await user.click(screen.getByRole("combobox", { name: `Change ${label} connection` }));
      expect(screen.queryByRole("option", { name: new RegExp(pending) })).not.toBeInTheDocument();
      expect(screen.queryByRole("option", { name: /engineering-github|other-connection/ })).not.toBeInTheDocument();
      await user.click(screen.getByRole("option", { name: new RegExp(selection) }));
      expect(onChange).toHaveBeenLastCalledWith({
        [provider]: { uses: selection },
        github: { uses: "engineering-github" },
      });
    },
  );

  it("keeps YAML-managed bindings visible and disables changes", () => {
    readOnly = true;
    const { onChange } = setup({ github: { uses: "engineering-github" } });
    expect(screen.getByText("engineering-github")).toBeVisible();
    expect(screen.getByRole("combobox", { name: "Add integration" })).toBeDisabled();
    expect(screen.getByRole("combobox", { name: "Change GitHub connection" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Remove GitHub connection" })).toBeDisabled();
    expect(onChange).not.toHaveBeenCalled();
  });

  it("blocks selection while loading and offers retry after a failed request", async () => {
    const request = vi
      .spyOn(api, "organizationsListIntegrations")
      .mockImplementation(() => new Promise<never>(() => {}));
    const { rerender } = render(
      <QueryClientProvider client={query}>
        <AutomationIntegrationSettings organizationId="loading-org" onChange={vi.fn()} />
      </QueryClientProvider>,
    );
    expect(screen.getByRole("combobox", { name: "Add integration" })).toBeDisabled();
    request.mockRejectedValue(new Error("Connection request failed"));
    rerender(
      <QueryClientProvider client={query}>
        <AutomationIntegrationSettings organizationId="error-org" onChange={vi.fn()} />
      </QueryClientProvider>,
    );
    expect(await screen.findByRole("alert")).toBeVisible();
    expect(screen.getByRole("combobox", { name: "Add integration" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(request).toHaveBeenCalledTimes(3);
  });

  it("explains when no eligible connection is available", async () => {
    query.setQueryData(integrationKeys.connected("org-1"), []);
    const { user } = setup();
    await user.click(screen.getByRole("combobox", { name: "Add integration" }));
    expect(screen.queryByRole("option")).not.toBeInTheDocument();
    expect(screen.getByText(/no ready connections/i)).toBeVisible();
  });
});
