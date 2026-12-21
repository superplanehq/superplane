import type { OrganizationsIntegration } from "@/api-client";
import * as sdk from "@/api-client/sdk.gen";
import { TooltipProvider } from "@/ui/tooltip";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "bun:test";
import { MemoryRouter, Route, Routes } from "react-router";
import { IntegrationDetailsRoute } from ".";

vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ canAct: () => true, isLoading: false }),
}));

afterEach(() => vi.restoreAllMocks());

it("restores GitLab authorization after a failed attempt without changing the configuration", async () => {
  const pending: OrganizationsIntegration = {
    metadata: { id: "gitlab-1", integrationName: "gitlab", name: "GitLab" },
    spec: { configuration: { authType: "appOAuth" } },
    status: { legacySetup: true, state: "pending" },
  };
  const restarted: OrganizationsIntegration = {
    ...pending,
    status: { ...pending.status, browserAction: { url: "https://gitlab.example/oauth/authorize", method: "GET" } },
  };
  vi.spyOn(sdk, "integrationsListIntegrations").mockResolvedValue({ data: { integrations: [] }, error: undefined });
  vi.spyOn(sdk, "organizationsDescribeIntegration")
    .mockResolvedValueOnce({ data: { integration: pending }, error: undefined })
    .mockResolvedValue({ data: { integration: restarted }, error: undefined });
  const update = vi
    .spyOn(sdk, "organizationsUpdateIntegration")
    .mockResolvedValue({ data: { integration: restarted }, error: undefined });

  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter initialEntries={["/org-1/settings/integrations/gitlab-1"]}>
        <TooltipProvider>
          <Routes>
            <Route
              path="/:organizationId/settings/integrations/:integrationId"
              element={<IntegrationDetailsRoute organizationId="org-1" />}
            />
          </Routes>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );

  fireEvent.click(await screen.findByRole("button", { name: "Restart GitLab authorization" }));

  expect(await screen.findByRole("button", { name: "Open GitLab" })).toBeEnabled();
  expect(update).toHaveBeenCalledTimes(1);
  expect(JSON.stringify(update.mock.calls[0]?.[0]?.body)).toBe("{}");
});
