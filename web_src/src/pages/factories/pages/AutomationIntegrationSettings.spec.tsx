import { expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { integrationKeys } from "@/hooks/useIntegrations";
import { AutomationIntegrationSettings } from "./AutomationIntegrationSettings";
import type { AutomationIntegrationBindings } from "../lib/customAutomationIntegrations";

test("keeps an unavailable Slack selection until the user selects a ready Slack connection", async () => {
  const organizationId = "selected-organization";
  const query = new QueryClient();
  query.setQueryData(integrationKeys.connected(organizationId), [
    { metadata: { id: "selected", name: "engineering-slack", integrationName: "slack" }, status: { state: "ready" } },
    { metadata: { id: "pending", name: "pending-slack", integrationName: "slack" }, status: { state: "pending" } },
    { metadata: { id: "github", name: "engineering-github", integrationName: "github" }, status: { state: "ready" } },
  ]);
  const changes: Array<AutomationIntegrationBindings | undefined> = [];
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={query}>
      <AutomationIntegrationSettings
        organizationId={organizationId}
        value={{ slack: { uses: "unavailable-slack" }, github: { uses: "engineering-github" } }}
        onChange={(next) => changes.push(next)}
      />
    </QueryClientProvider>,
  );
  const slack = screen.getByRole("combobox", { name: "Slack connection" });
  expect(slack).toHaveTextContent("unavailable-slack");
  expect(changes).toEqual([]);
  await user.click(slack);
  expect(screen.queryByRole("option", { name: "pending-slack" })).toBeNull();
  expect(screen.queryByRole("option", { name: "engineering-github" })).toBeNull();
  await user.click(screen.getByRole("option", { name: "engineering-slack" }));
  expect(changes).toEqual([{ slack: { uses: "engineering-slack" }, github: { uses: "engineering-github" } }]);
});
