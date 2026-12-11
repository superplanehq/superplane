import { expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { integrationKeys } from "@/hooks/useIntegrations";
import { AutomationIntegrationSettings } from "./AutomationIntegrationSettings";
import type { AutomationIntegrationBindings } from "../lib/customAutomationIntegrations";

test.each([
  ["aws", "AWS"],
  ["slack", "Slack"],
  ["gcp", "Google Cloud"],
] as const)("keeps an unavailable %s selection until the user selects a ready connection", async (provider, label) => {
  const organizationId = "selected-organization";
  const query = new QueryClient();
  query.setQueryData(integrationKeys.connected(organizationId), [
    { metadata: { id: "selected", name: "engineering", integrationName: provider }, status: { state: "ready" } },
    { metadata: { id: "pending", name: "pending", integrationName: provider }, status: { state: "pending" } },
    { metadata: { id: "github", name: "engineering-github", integrationName: "github" }, status: { state: "ready" } },
  ]);
  const changes: Array<AutomationIntegrationBindings | undefined> = [];
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={query}>
      <AutomationIntegrationSettings
        organizationId={organizationId}
        value={{ [provider]: { uses: "unavailable" }, github: { uses: "engineering-github" } }}
        onChange={(next) => changes.push(next)}
      />
    </QueryClientProvider>,
  );
  const connection = screen.getByRole("combobox", { name: `${label} connection` });
  expect(connection).toHaveTextContent("unavailable");
  expect(changes).toEqual([]);
  await user.click(connection);
  expect(screen.queryByRole("option", { name: "pending" })).toBeNull();
  expect(screen.queryByRole("option", { name: "engineering-github" })).toBeNull();
  await user.click(screen.getByRole("option", { name: "engineering" }));
  expect(changes).toEqual([{ [provider]: { uses: "engineering" }, github: { uses: "engineering-github" } }]);
});
