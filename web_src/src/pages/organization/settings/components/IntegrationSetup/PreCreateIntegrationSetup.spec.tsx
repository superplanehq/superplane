import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import type * as SdkGen from "@/api-client/sdk.gen";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { unmockedSrc } from "@/test/unmockedModule";
import { IntegrationSetup } from ".";

const {
  integrationsListIntegrations,
  organizationsDescribeIntegration,
  organizationsListIntegrations,
  organizationsNextIntegrationSetupStep,
} = vi.hoisted(() => ({
  integrationsListIntegrations: vi.fn(),
  organizationsDescribeIntegration: vi.fn(),
  organizationsListIntegrations: vi.fn(),
  organizationsNextIntegrationSetupStep: vi.fn(),
}));

vi.mock("@/api-client/sdk.gen", () => {
  const actual = unmockedSrc<typeof SdkGen>("api-client/sdk.gen");
  return {
    ...actual,
    integrationsListIntegrations,
    organizationsDescribeIntegration,
    organizationsListIntegrations,
    organizationsNextIntegrationSetupStep,
  };
});

function renderIntegrationSetup(search = "") {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[`/org-123/settings/integrations/setup/github${search}`]}>
        <Routes>
          <Route
            path="/:organizationId/settings/integrations/setup/:integrationName"
            element={<IntegrationSetup organizationId="org-123" />}
          />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("PreCreateIntegrationSetup", () => {
  beforeEach(() => {
    organizationsDescribeIntegration.mockReset();
    organizationsNextIntegrationSetupStep.mockReset();
    integrationsListIntegrations.mockResolvedValue({
      data: {
        integrations: [{ name: "github", label: "GitHub", capabilities: [] }],
      },
    });
    organizationsListIntegrations.mockResolvedValue({ data: { integrations: [] } });
    organizationsDescribeIntegration.mockResolvedValue({ data: { integration: null } });
  });

  it("does not ask users to name a GitHub connection", async () => {
    renderIntegrationSetup();

    expect(await screen.findByRole("button", { name: "Continue" })).toBeEnabled();
    expect(screen.queryByLabelText("Name")).not.toBeInTheDocument();
    expect(
      screen.getByText("SuperPlane will create a GitHub App on your user account or organization."),
    ).toBeInTheDocument();
    expect(screen.getByText("The next step asks which account owns the app.")).toBeInTheDocument();
  });

  it.each([undefined, "stale"])("refreshes revision %s without submitting the refreshed step", async (revision) => {
    const user = userEvent.setup();
    const describe = (revision: string | undefined, label: string) => ({
      data: {
        integration: {
          metadata: { id: "connection" },
          status: {
            setupState: {
              revision,
              currentStep: { type: "DONE", label },
            },
          },
        },
      },
    });
    organizationsDescribeIntegration
      .mockResolvedValueOnce(describe(revision, "Original step"))
      .mockResolvedValue(describe("fresh", "Refreshed step"));
    organizationsNextIntegrationSetupStep.mockResolvedValue(describe("next", "Next step"));
    if (revision) {
      organizationsNextIntegrationSetupStep.mockRejectedValueOnce({
        details: [{ domain: "superplane.com", reason: "SETUP_STEP_CHANGED" }],
      });
    }
    renderIntegrationSetup("?integrationId=connection");

    await user.click(await screen.findByRole("button", { name: "Finish" }));
    await screen.findByRole("heading", { name: "Refreshed step" });
    expect(organizationsNextIntegrationSetupStep).toHaveBeenCalledTimes(revision ? 1 : 0);

    await user.click(screen.getByRole("button", { name: "Finish" }));
    await waitFor(() =>
      expect(organizationsNextIntegrationSetupStep).toHaveBeenLastCalledWith(
        expect.objectContaining({ body: expect.objectContaining({ expectedStepRevision: "fresh" }) }),
      ),
    );
  });
});
