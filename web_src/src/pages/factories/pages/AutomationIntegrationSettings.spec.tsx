import { expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { integrationKeys } from "@/hooks/useIntegrations";
import { AutomationIntegrationSettings } from "./AutomationIntegrationSettings";
import type { AutomationIntegrationBindings } from "../lib/customAutomationIntegrations";

test("keeps an unavailable AWS selection until the user selects a ready AWS connection", async () => {
  const organizationId = "selected-organization";
  const query = new QueryClient();
  query.setQueryData(integrationKeys.connected(organizationId), [
    { metadata: { id: "selected", name: "engineering-aws", integrationName: "aws" }, status: { state: "ready" } },
    { metadata: { id: "pending", name: "pending-aws", integrationName: "aws" }, status: { state: "pending" } },
    { metadata: { id: "github", name: "engineering-github", integrationName: "github" }, status: { state: "ready" } },
  ]);
  const changes: Array<AutomationIntegrationBindings | undefined> = [];
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={query}>
      <AutomationIntegrationSettings
        organizationId={organizationId}
        value={{ aws: { uses: "unavailable-aws" }, github: { uses: "engineering-github" } }}
        onChange={(next) => changes.push(next)}
      />
    </QueryClientProvider>,
  );
  const aws = screen.getByRole("combobox", { name: "AWS connection" });
  expect(aws).toHaveTextContent("unavailable-aws");
  expect(changes).toEqual([]);
  await user.click(aws);
  expect(screen.queryByRole("option", { name: "pending-aws" })).toBeNull();
  expect(screen.queryByRole("option", { name: "engineering-github" })).toBeNull();
  await user.click(screen.getByRole("option", { name: "engineering-aws" }));
  expect(changes).toEqual([{ aws: { uses: "engineering-aws" }, github: { uses: "engineering-github" } }]);
});
