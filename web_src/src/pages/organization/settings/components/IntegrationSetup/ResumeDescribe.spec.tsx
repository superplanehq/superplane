import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen } from "@testing-library/react";
import { it, expect, vi } from "bun:test";
import { MemoryRouter, Route, Routes } from "react-router";
import type * as SdkGen from "@/api-client/sdk.gen";
import { fetchIntegration, integrationKeys } from "@/hooks/useIntegrations";
import { unmockedSrc } from "@/test/unmockedModule";
import { IntegrationSetup } from ".";

const { describeIntegration } = vi.hoisted(() => ({ describeIntegration: vi.fn() }));

vi.mock("@/api-client/sdk.gen", () => ({
  ...unmockedSrc<typeof SdkGen>("api-client/sdk.gen"),
  integrationsListIntegrations: async () => ({ data: { integrations: [{ name: "github" }] } }),
  organizationsListIntegrations: async () => ({ data: { integrations: [] } }),
  organizationsDescribeIntegration: describeIntegration,
}));

it("shows the setup step when an in-flight describe finishes before the cache subscription", async () => {
  const queryClient = new QueryClient();
  const response = {
    data: {
      integration: {
        metadata: { id: "connection" },
        status: { setupState: { currentStep: { type: "DONE", label: "Described step" } } },
      },
    },
  };
  let finishDescribe!: () => void;
  describeIntegration.mockReturnValueOnce(new Promise((resolve) => (finishDescribe = () => resolve(response))));
  const request = queryClient.fetchQuery({
    queryKey: integrationKeys.integration("org-123", "connection"),
    queryFn: ({ signal }) => fetchIntegration("org-123", "connection", signal),
  });
  const cache = queryClient.getQueryCache();
  const subscribe = cache.subscribe.bind(cache);
  // Defer the first listener until the real request has emitted its success event.
  const subscription = vi.spyOn(cache, "subscribe").mockImplementationOnce((listener) => {
    let unsubscribe: (() => void) | undefined;
    let disposed = false;
    void request.then(() => {
      if (!disposed) unsubscribe = subscribe(listener);
    });
    return () => {
      disposed = true;
      unsubscribe?.();
    };
  });

  try {
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={["/org-123/settings/integrations/setup/github?integrationId=connection"]}>
          <Routes>
            <Route
              path="/:organizationId/settings/integrations/setup/:integrationName"
              element={<IntegrationSetup organizationId="org-123" />}
            />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await act(async () => {
      finishDescribe();
      await request;
    });
    expect(await screen.findByRole("heading", { name: "Described step" })).toBeVisible();
  } finally {
    subscription.mockRestore();
  }
});
