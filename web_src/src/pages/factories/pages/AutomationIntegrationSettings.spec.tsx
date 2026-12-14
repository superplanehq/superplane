import { expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { integrationKeys } from "@/hooks/useIntegrations";
import { AutomationIntegrationSettings } from "./AutomationIntegrationSettings";
import type { AutomationIntegrationBindings } from "../lib/customAutomationIntegrations";

test.each([
  ["datadog", "Datadog"],
  ["gitlab", "GitLab"],
  ["linear", "Linear"],
  ["sentry", "Sentry"],
  ["slack", "Slack"],
] as const)("keeps an unavailable %s selection until a ready connection is selected", async (provider, label) => {
  const organizationId = "selected-organization";
  const selection = `engineering-${provider}`;
  const pending = `pending-${provider}`;
  const unavailable = `unavailable-${provider}`;
  const query = new QueryClient();
  query.setQueryData(integrationKeys.connected(organizationId), [
    { metadata: { id: "selected", name: selection, integrationName: provider }, status: { state: "ready" } },
    { metadata: { id: "pending", name: pending, integrationName: provider }, status: { state: "pending" } },
    { metadata: { id: "github", name: "engineering-github", integrationName: "github" }, status: { state: "ready" } },
  ]);
  query.setQueryData(integrationKeys.connected("another-organization"), [
    { metadata: { id: "foreign", name: "other-connection", integrationName: provider }, status: { state: "ready" } },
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
  const connection = screen.getByRole("combobox", {
    name: `${label} connection`,
  });
  expect(connection).toHaveTextContent(unavailable);
  expect(changes).toEqual([]);
  await user.click(connection);
  expect(screen.queryByRole("option", { name: pending })).toBeNull();
  expect(screen.queryByRole("option", { name: "engineering-github" })).toBeNull();
  expect(screen.queryByRole("option", { name: "other-connection" })).toBeNull();
  await user.click(screen.getByRole("option", { name: selection }));
  expect(changes).toEqual([{ [provider]: { uses: selection }, github: { uses: "engineering-github" } }]);
});
