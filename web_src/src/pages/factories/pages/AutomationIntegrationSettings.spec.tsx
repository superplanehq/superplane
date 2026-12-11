import { expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { integrationKeys } from "@/hooks/useIntegrations";
import { AutomationIntegrationSettings } from "./AutomationIntegrationSettings";
import type { AutomationIntegrationBindings } from "../lib/customAutomationIntegrations";

test.each([
  ["slack", "Slack"],
  ["datadog", "Datadog"],
] as const)("keeps an unavailable %s selection until the user selects a ready connection", async (provider, label) => {
  const organizationId = "selected-organization";
  const query = new QueryClient();
  query.setQueryData(integrationKeys.connected(organizationId), [
    {
      metadata: { id: "selected", name: `engineering-${provider}`, integrationName: provider },
      status: { state: "ready" },
    },
    {
      metadata: { id: "pending", name: `pending-${provider}`, integrationName: provider },
      status: { state: "pending" },
    },
    { metadata: { id: "github", name: "engineering-github", integrationName: "github" }, status: { state: "ready" } },
  ]);
  const changes: Array<AutomationIntegrationBindings | undefined> = [];
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={query}>
      <AutomationIntegrationSettings
        organizationId={organizationId}
        value={{ [provider]: { uses: `unavailable-${provider}` }, github: { uses: "engineering-github" } }}
        onChange={(next) => changes.push(next)}
      />
    </QueryClientProvider>,
  );
  const connection = screen.getByRole("combobox", { name: `${label} connection` });
  expect(connection).toHaveTextContent(`unavailable-${provider}`);
  expect(changes).toEqual([]);
  await user.click(connection);
  expect(screen.queryByRole("option", { name: `pending-${provider}` })).toBeNull();
  expect(screen.queryByRole("option", { name: "engineering-github" })).toBeNull();
  await user.click(screen.getByRole("option", { name: `engineering-${provider}` }));
  expect(changes).toEqual([
    { [provider]: { uses: `engineering-${provider}` }, github: { uses: "engineering-github" } },
  ]);
});
