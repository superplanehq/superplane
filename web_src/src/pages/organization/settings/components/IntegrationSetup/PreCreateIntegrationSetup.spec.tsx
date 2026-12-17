import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Link, MemoryRouter, Route, Routes } from "react-router";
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
        <Link to="?integrationId=other">Switch integration</Link>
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

  it("offers to retry a failed resume instead of offering to create an integration", async () => {
    const user = userEvent.setup();
    organizationsDescribeIntegration.mockRejectedValueOnce(new Error("Could not load integration"));
    organizationsDescribeIntegration.mockResolvedValue({
      data: {
        integration: {
          metadata: { id: "connection" },
          status: { setupState: { revision: "current", currentStep: { type: "DONE" } } },
        },
      },
    });
    renderIntegrationSetup("?integrationId=connection");

    expect(await screen.findByRole("alert")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Continue" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("button", { name: "Finish" })).toBeEnabled();
  });

  it("keeps edits made during a refresh of the same input step", async () => {
    const user = userEvent.setup();
    const describe = (revision?: string) => ({
      data: {
        integration: {
          metadata: { id: "connection" },
          status: {
            setupState: {
              revision,
              currentStep: {
                name: "account",
                type: "INPUTS",
                inputs: [{ name: "owner", label: "Owner", type: "string" }],
              },
            },
          },
        },
      },
    });
    let finishRefresh!: (response: ReturnType<typeof describe>) => void;
    const refresh = new Promise<ReturnType<typeof describe>>((resolve) => (finishRefresh = resolve));
    organizationsDescribeIntegration.mockResolvedValueOnce(describe()).mockReturnValueOnce(refresh);
    organizationsNextIntegrationSetupStep.mockResolvedValue(describe("next"));
    renderIntegrationSetup("?integrationId=connection");

    const owner = await screen.findByTestId("string-field-owner");
    await user.type(owner, "acme");
    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.type(owner, "-dev");
    finishRefresh(describe("fresh"));
    await user.click(await screen.findByRole("button", { name: "Next" }));

    expect(organizationsNextIntegrationSetupStep).toHaveBeenCalledWith(
      expect.objectContaining({
        body: expect.objectContaining({ expectedStepRevision: "fresh", inputs: { owner: "acme-dev" } }),
      }),
    );
  });

  it("keeps capability opt-outs when only the revision changes", async () => {
    const user = userEvent.setup();
    integrationsListIntegrations.mockResolvedValue({
      data: {
        integrations: [
          {
            name: "github",
            label: "GitHub",
            capabilities: [
              { name: "read", label: "Read" },
              { name: "write", label: "Write" },
            ],
          },
        ],
      },
    });
    const describe = (revision?: string) => ({
      data: {
        integration: {
          metadata: { id: "connection" },
          status: {
            setupState: {
              revision,
              currentStep: { name: "permissions", type: "CAPABILITY_SELECTION", capabilities: ["read", "write"] },
            },
          },
        },
      },
    });
    organizationsDescribeIntegration.mockResolvedValueOnce(describe()).mockResolvedValue(describe("fresh"));
    organizationsNextIntegrationSetupStep.mockResolvedValue(describe("next"));
    renderIntegrationSetup("?integrationId=connection");

    await user.click(await screen.findByRole("row", { name: /^Selected: write/ }));
    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(await screen.findByRole("button", { name: "Next" }));

    expect(organizationsNextIntegrationSetupStep).toHaveBeenCalledWith(
      expect.objectContaining({
        body: expect.objectContaining({ expectedStepRevision: "fresh", capabilities: ["read"] }),
      }),
    );
  });

  it("does not replace a different integration with a late refresh response", async () => {
    const user = userEvent.setup();
    const describe = (id: string, label: string, revision?: string) => ({
      data: {
        integration: {
          metadata: { id },
          status: { setupState: { revision, currentStep: { type: "DONE", label } } },
        },
      },
    });
    let finishRefresh!: (response: ReturnType<typeof describe>) => void;
    const refresh = new Promise<ReturnType<typeof describe>>((resolve) => (finishRefresh = resolve));
    organizationsDescribeIntegration
      .mockResolvedValueOnce(describe("connection", "Original step"))
      .mockReturnValueOnce(refresh)
      .mockResolvedValue(describe("other", "Other integration step", "other"));
    renderIntegrationSetup("?integrationId=connection");

    await user.click(await screen.findByRole("button", { name: "Finish" }));
    await user.click(screen.getByRole("link", { name: "Switch integration" }));
    await screen.findByRole("heading", { name: "Other integration step" });
    await act(async () => finishRefresh(describe("connection", "Late refresh", "fresh")));

    expect(screen.getByRole("heading", { name: "Other integration step" })).toBeVisible();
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
