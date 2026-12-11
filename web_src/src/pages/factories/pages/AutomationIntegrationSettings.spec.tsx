import { expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { integrationKeys } from "@/hooks/useIntegrations";
import { AutomationIntegrationSettings } from "./AutomationIntegrationSettings";
import type { AutomationIntegrationBindings } from "../lib/customAutomationIntegrations";

test.each([
  { provider: "slack", label: "Slack" },
  { provider: "pagerduty", label: "PagerDuty" },
] as const)(
  "keeps an unavailable $label selection until the user selects a ready connection",
  async ({ provider, label }) => {
    const organizationId = "selected-organization";
    const ready = `engineering-${provider}`;
    const pending = `pending-${provider}`;
    const unavailable = `unavailable-${provider}`;
    const query = new QueryClient();
    query.setQueryData(integrationKeys.connected(organizationId), [
      { metadata: { id: "selected", name: ready, integrationName: provider }, status: { state: "ready" } },
      { metadata: { id: "pending", name: pending, integrationName: provider }, status: { state: "pending" } },
      { metadata: { id: "github", name: "engineering-github", integrationName: "github" }, status: { state: "ready" } },
    ]);
    const changes: Array<AutomationIntegrationBindings | undefined> = [];
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={query}>
        <AutomationIntegrationSettings
          organizationId={organizationId}
          value={{ [provider]: { uses: unavailable }, github: { uses: "engineering-github" } }}
          onChange={(next) => changes.push(next)}
        />
      </QueryClientProvider>,
    );
    const selector = screen.getByRole("combobox", { name: `${label} connection` });
    expect(selector).toHaveTextContent(unavailable);
    expect(changes).toEqual([]);
    await user.click(selector);
    expect(screen.queryByRole("option", { name: pending })).toBeNull();
    expect(screen.queryByRole("option", { name: "engineering-github" })).toBeNull();
    await user.click(screen.getByRole("option", { name: ready }));
    expect(changes).toEqual([{ [provider]: { uses: ready }, github: { uses: "engineering-github" } }]);
  },
);
