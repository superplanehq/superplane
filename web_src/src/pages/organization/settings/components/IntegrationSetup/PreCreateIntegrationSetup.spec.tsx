import { onlineManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Link, MemoryRouter, Route, Routes } from "react-router";
import { Toaster } from "sonner";
import type * as SdkGen from "@/api-client/sdk.gen";
import type { OrganizationsIntegration } from "@/api-client";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { unmockedSrc } from "@/test/unmockedModule";
import { integrationKeys } from "@/hooks/useIntegrations";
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

function renderIntegrationSetup(
  search = "",
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  }),
) {
  const view = render(
    <QueryClientProvider client={queryClient}>
      <Toaster />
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
  return { ...view, queryClient };
}

const resumeKey = integrationKeys.integration("org-123", "connection");
const stepChanged = { details: [{ domain: "superplane.com", reason: "SETUP_STEP_CHANGED" }] };

function describeDoneStep(revision: string | undefined, label: string) {
  return {
    data: {
      integration: {
        metadata: { id: "connection" },
        status: { setupState: { revision, currentStep: { type: "DONE", label } } },
      },
    },
  };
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

  it("offers recovery for a failed resume while the catalog is still loading", async () => {
    const user = userEvent.setup();
    let finishCatalog!: () => void;
    integrationsListIntegrations.mockReturnValueOnce(
      new Promise((resolve) => {
        finishCatalog = () => resolve({ data: { integrations: [] } });
      }),
    );
    organizationsDescribeIntegration.mockResolvedValueOnce({ data: {} });
    organizationsDescribeIntegration.mockResolvedValue(describeDoneStep("current", "Current step"));
    renderIntegrationSetup("?integrationId=connection");

    expect(await screen.findByRole("alert")).toBeVisible();
    expect(screen.getByRole("link", { name: "Back to Integrations" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Continue" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    await act(async () => finishCatalog());
    expect(await screen.findByRole("button", { name: "Finish" })).toBeEnabled();
  });

  it("offers a way back while offline and resumes setup when the connection returns", async () => {
    organizationsDescribeIntegration.mockResolvedValue(describeDoneStep("current", "Current step"));
    onlineManager.setOnline(false);
    const { unmount } = renderIntegrationSetup("?integrationId=connection");

    try {
      expect(await screen.findByRole("alert")).toHaveTextContent(/offline/i);
      expect(screen.getByRole("link", { name: /integrations/i })).toHaveAttribute(
        "href",
        "/org-123/settings/integrations",
      );
      expect(organizationsDescribeIntegration).not.toHaveBeenCalled();

      await act(async () => onlineManager.setOnline(true));
      expect(await screen.findByRole("button", { name: "Finish" })).toBeEnabled();
    } finally {
      unmount();
      onlineManager.setOnline(true);
    }
  });

  it.each([
    { change: "revision", keepOwner: true },
    { change: "capability order", keepOwner: true },
    { change: "nested configuration key order", keepOwner: true },
    { change: "configuration array order", keepOwner: false },
    { change: "instructions", keepOwner: false },
    { change: "field definition", keepOwner: false },
  ])("reconciles drafts when refreshing changes the $change", async ({ change, keepOwner }) => {
    const user = userEvent.setup();
    const capabilities: NonNullable<NonNullable<OrganizationsIntegration["status"]>["capabilities"]> = [
      { name: "read", state: "STATE_ENABLED" },
      { name: "write", state: "STATE_DISABLED" },
    ];
    const describe = (revision?: string, capabilityStates = capabilities) => ({
      data: {
        integration: {
          metadata: { id: "connection" },
          spec: {
            configuration: {
              target: [
                revision && change === "nested configuration key order"
                  ? { project: "test", organization: "acme" }
                  : { organization: "acme", project: "test" },
              ],
              priority: revision && change === "configuration array order" ? ["write", "read"] : ["read", "write"],
            },
          },
          status: {
            capabilities: capabilityStates,
            setupState: {
              revision: revision || "original",
              currentStep: {
                name: "account",
                type: "INPUTS",
                instructions: revision && change === "instructions" ? "Use the new organization." : "Use Acme.",
                inputs: [
                  {
                    name: "owner",
                    label: "Owner",
                    type: "string",
                    required: Boolean(revision && change === "field definition"),
                  },
                  {
                    name: "ownerType",
                    label: "Owner Type",
                    type: "string",
                    required: true,
                    defaultValue: "organization",
                  },
                  { name: "token", label: "Token", type: "string", sensitive: true, required: true },
                ],
              },
            },
          },
        },
      },
    });
    let finishRefresh!: (response: ReturnType<typeof describe>) => void;
    const refresh = new Promise<ReturnType<typeof describe>>((resolve) => (finishRefresh = resolve));
    organizationsDescribeIntegration.mockResolvedValueOnce(describe()).mockReturnValueOnce(refresh);
    organizationsNextIntegrationSetupStep.mockRejectedValueOnce(stepChanged).mockResolvedValue(describe("next"));
    renderIntegrationSetup("?integrationId=connection");

    const owner = await screen.findByTestId("string-field-owner");
    await user.type(owner, "acme-dev");
    await user.type(screen.getByTestId("string-field-token"), "old-token");
    await user.click(screen.getByRole("button", { name: "Next" }));
    const fresh = describe("fresh", change === "capability order" ? [...capabilities].reverse() : capabilities);
    await act(async () => finishRefresh(fresh));
    const next = await screen.findByRole("button", { name: "Next" });
    expect(screen.getByTestId("string-field-owner")).toHaveValue(keepOwner ? "acme-dev" : "");
    expect(screen.getByTestId("string-field-token")).toHaveValue("");
    await user.click(next);
    expect(organizationsNextIntegrationSetupStep).toHaveBeenCalledTimes(1);

    if (!keepOwner) await user.type(screen.getByTestId("string-field-owner"), "other");
    await user.type(screen.getByTestId("string-field-token"), "new-token");
    await user.click(next);

    expect(organizationsNextIntegrationSetupStep).toHaveBeenCalledWith(
      expect.objectContaining({
        body: expect.objectContaining({
          expectedStepRevision: "fresh",
          inputs: { owner: keepOwner ? "acme-dev" : "other", ownerType: "organization", token: "new-token" },
        }),
      }),
    );
  });

  it.each(["before", "after"])("uses the conflict refresh when an older describe returns %s it", async (order) => {
    const user = userEvent.setup();
    const describe = (revision: string) => ({
      data: {
        integration: {
          metadata: { id: "connection" },
          status: { setupState: { revision, currentStep: { type: "DONE", label: `Step ${revision}` } } },
        },
      },
    });
    let finishBackground!: (response: ReturnType<typeof describe>) => void;
    let finishRecovery!: (response: ReturnType<typeof describe>) => void;
    organizationsDescribeIntegration
      .mockResolvedValueOnce(describe("A"))
      .mockReturnValueOnce(new Promise((resolve) => (finishBackground = resolve)))
      .mockReturnValueOnce(new Promise((resolve) => (finishRecovery = resolve)))
      .mockResolvedValue(describe("D"));
    organizationsNextIntegrationSetupStep.mockRejectedValueOnce(stepChanged).mockResolvedValue(describe("D"));
    const { queryClient } = renderIntegrationSetup("?integrationId=connection");
    const finish = await screen.findByRole("button", { name: "Finish" });
    const background = queryClient.refetchQueries({ queryKey: resumeKey, exact: true });
    await user.click(finish);
    await waitFor(() => expect(organizationsDescribeIntegration).toHaveBeenCalledTimes(3));

    const completeBackground = () =>
      act(async () => {
        finishBackground(describe("B"));
        await background;
      });
    if (order === "before") await completeBackground();
    await act(async () => finishRecovery(describe("C")));
    if (order === "after") await completeBackground();

    expect(await screen.findByRole("heading", { name: "Step C" })).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Finish" }));
    await waitFor(() =>
      expect(organizationsNextIntegrationSetupStep).toHaveBeenLastCalledWith(
        expect.objectContaining({ body: expect.objectContaining({ expectedStepRevision: "C" }) }),
      ),
    );
  });

  it("clears the credential draft when the resumed capability state changes at the same revision", async () => {
    const user = userEvent.setup();
    const describe = (state: "STATE_ENABLED" | "STATE_DISABLED"): OrganizationsIntegration => ({
      metadata: { id: "connection" },
      status: {
        capabilities: [{ name: "read", state }],
        setupState: {
          revision: "current",
          currentStep: {
            name: "account",
            type: "INPUTS",
            inputs: [{ name: "token", label: "Token", type: "string", sensitive: true }],
          },
        },
      },
    });
    organizationsDescribeIntegration.mockResolvedValue({ data: { integration: describe("STATE_ENABLED") } });
    const { queryClient } = renderIntegrationSetup("?integrationId=connection");

    await user.type(await screen.findByTestId("string-field-token"), "old-token");
    queryClient.setQueryData(resumeKey, describe("STATE_DISABLED"));

    await waitFor(() => expect(screen.getByTestId("string-field-token")).toHaveValue(""));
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
    organizationsDescribeIntegration.mockResolvedValueOnce(describe("original")).mockResolvedValue(describe("fresh"));
    organizationsNextIntegrationSetupStep.mockRejectedValueOnce(stepChanged).mockResolvedValue(describe("next"));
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
    const other = describeDoneStep("other", "Other integration step");
    other.data.integration.metadata.id = "other";
    let finishRefresh!: (response: ReturnType<typeof describeDoneStep>) => void;
    organizationsDescribeIntegration
      .mockResolvedValueOnce(describeDoneStep(undefined, "Original step"))
      .mockReturnValueOnce(new Promise((resolve) => (finishRefresh = resolve)))
      .mockResolvedValue(other);
    renderIntegrationSetup("?integrationId=connection");

    await user.click(await screen.findByRole("button", { name: "Refresh step" }));
    await waitFor(() => expect(organizationsDescribeIntegration).toHaveBeenCalledTimes(2));
    await user.click(screen.getByRole("link", { name: "Switch integration" }));
    await screen.findByRole("heading", { name: "Other integration step" });
    await act(async () => finishRefresh(describeDoneStep("fresh", "Late refresh")));

    expect(screen.getByRole("heading", { name: "Other integration step" })).toBeVisible();
  });

  it.each([undefined, "stale"])("refreshes revision %s without submitting the refreshed step", async (revision) => {
    const user = userEvent.setup();
    organizationsDescribeIntegration
      .mockResolvedValueOnce(describeDoneStep(revision, "Original step"))
      .mockResolvedValue(describeDoneStep("fresh", "Refreshed step"));
    organizationsNextIntegrationSetupStep.mockResolvedValue(describeDoneStep("next", "Next step"));
    if (revision) organizationsNextIntegrationSetupStep.mockRejectedValueOnce(stepChanged);
    renderIntegrationSetup("?integrationId=connection");

    const refresh = await screen.findByRole("button", { name: revision ? "Finish" : "Refresh step" });
    if (!revision) expect(screen.queryByRole("button", { name: "Finish" })).not.toBeInTheDocument();
    await user.click(refresh);
    await screen.findByRole("heading", { name: "Refreshed step" });
    expect(organizationsNextIntegrationSetupStep).toHaveBeenCalledTimes(revision ? 1 : 0);

    await user.click(screen.getByRole("button", { name: "Finish" }));
    await waitFor(() =>
      expect(organizationsNextIntegrationSetupStep).toHaveBeenLastCalledWith(
        expect.objectContaining({ body: expect.objectContaining({ expectedStepRevision: "fresh" }) }),
      ),
    );
  });

  it("keeps integration details available when recovery describes a step without a revision", async () => {
    const user = userEvent.setup();
    const refreshed = describeDoneStep(undefined, "Unusable step");
    organizationsDescribeIntegration
      .mockResolvedValueOnce(describeDoneStep("stale", "Original step"))
      .mockResolvedValue(refreshed);
    organizationsNextIntegrationSetupStep.mockRejectedValueOnce(stepChanged);
    const { queryClient } = renderIntegrationSetup("?integrationId=connection");

    await user.click(await screen.findByRole("button", { name: "Finish" }));
    await waitFor(() =>
      expect(queryClient.getQueryState(resumeKey)).toMatchObject({
        status: "success",
        data: refreshed.data.integration,
      }),
    );
    expect(screen.getByRole("heading", { name: "Original step" })).toBeVisible();
  });

  it("releases setup controls when a recovery request fails offline", async () => {
    const user = userEvent.setup();
    organizationsDescribeIntegration
      .mockResolvedValueOnce(describeDoneStep(undefined, "Original step"))
      .mockRejectedValue(new Error("Network unavailable"));
    const { unmount } = renderIntegrationSetup("?integrationId=connection");
    const refresh = await screen.findByRole("button", { name: "Refresh step" });

    onlineManager.setOnline(false);
    try {
      await user.click(refresh);
      await waitFor(() => expect(screen.getByRole("button", { name: "Delete" })).toBeEnabled());
      expect(refresh).toBeEnabled();
    } finally {
      unmount();
      onlineManager.setOnline(true);
    }
  });

  it("submits the replacement revision after a live update cancels conflict recovery", async () => {
    const user = userEvent.setup();
    organizationsDescribeIntegration
      .mockResolvedValueOnce(describeDoneStep("stale", "Original step"))
      .mockReturnValueOnce(new Promise(() => {}))
      .mockResolvedValue(describeDoneStep("fresh", "Replacement step"));
    organizationsNextIntegrationSetupStep
      .mockRejectedValueOnce(stepChanged)
      .mockResolvedValue(describeDoneStep("next", "Next step"));
    const { queryClient } = renderIntegrationSetup("?integrationId=connection");

    await user.click(await screen.findByRole("button", { name: "Finish" }));
    await waitFor(() => expect(organizationsDescribeIntegration).toHaveBeenCalledTimes(2));
    await act(async () => queryClient.invalidateQueries({ queryKey: resumeKey, exact: true }));

    expect(await screen.findByRole("heading", { name: "Replacement step" })).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Finish" }));
    await waitFor(() =>
      expect(organizationsNextIntegrationSetupStep).toHaveBeenLastCalledWith(
        expect.objectContaining({ body: expect.objectContaining({ expectedStepRevision: "fresh" }) }),
      ),
    );
  });

  it("releases setup controls if the replacement describe pauses before retrying", async () => {
    const user = userEvent.setup();
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: 1, retryDelay: 0 } } });
    let failReplacement!: (error: Error) => void;
    organizationsDescribeIntegration
      .mockResolvedValueOnce(describeDoneStep("stale", "Original step"))
      .mockReturnValueOnce(new Promise(() => {}))
      .mockReturnValueOnce(new Promise((_, reject) => (failReplacement = reject)));
    organizationsNextIntegrationSetupStep.mockRejectedValueOnce(stepChanged);
    const { unmount } = renderIntegrationSetup("?integrationId=connection", queryClient);

    try {
      await user.click(await screen.findByRole("button", { name: "Finish" }));
      await waitFor(() => expect(organizationsDescribeIntegration).toHaveBeenCalledTimes(2));
      await act(async () => {
        void queryClient.invalidateQueries({ queryKey: resumeKey, exact: true });
      });
      await waitFor(() => expect(organizationsDescribeIntegration).toHaveBeenCalledTimes(3));
      onlineManager.setOnline(false);
      await act(async () => failReplacement(new Error("Network unavailable")));

      await waitFor(() => expect(queryClient.getQueryState(resumeKey)?.fetchStatus).toBe("paused"));
      await waitFor(() => expect(screen.getByRole("button", { name: "Delete" })).toBeEnabled());
      expect(screen.getByRole("button", { name: "Refresh step" })).toBeEnabled();
    } finally {
      unmount();
      onlineManager.setOnline(true);
    }
  });

  it.each(["canceled", "empty"])("offers a retry and keeps cached details when recovery is %s", async (failure) => {
    const user = userEvent.setup();
    const original = describeDoneStep("stale", "Original step");
    organizationsDescribeIntegration
      .mockResolvedValueOnce(original)
      .mockReturnValueOnce(failure === "empty" ? Promise.resolve({ data: {} }) : new Promise(() => {}))
      .mockResolvedValue(describeDoneStep("fresh", "Refreshed step"));
    organizationsNextIntegrationSetupStep.mockRejectedValueOnce(stepChanged);
    const { queryClient } = renderIntegrationSetup("?integrationId=connection");

    await user.click(await screen.findByRole("button", { name: "Finish" }));
    await waitFor(() => expect(organizationsDescribeIntegration).toHaveBeenCalledTimes(2));
    if (failure === "canceled") await act(() => queryClient.cancelQueries({ queryKey: resumeKey, exact: true }));

    expect(await screen.findByText("Could not load the current setup step. Try again.")).toBeVisible();
    expect(queryClient.getQueryState(resumeKey)).toMatchObject({
      status: failure === "empty" ? "error" : "success",
      data: original.data.integration,
    });
    expect(screen.queryByRole("button", { name: "Finish" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Refresh step" }));
    expect(await screen.findByRole("heading", { name: "Refreshed step" })).toBeVisible();
  });

  it("keeps waiting for the describe after a revisionless cache write", async () => {
    const queryClient = new QueryClient();
    queryClient.setQueryData(resumeKey, describeDoneStep(undefined, "Unusable step").data.integration);
    organizationsDescribeIntegration.mockReturnValueOnce(new Promise(() => {}));
    renderIntegrationSetup("?integrationId=connection", queryClient);

    await act(async () => {
      queryClient.setQueryData(resumeKey, describeDoneStep(undefined, "New cache write").data.integration);
      await new Promise((resolve) => setTimeout(resolve, 50));
    });
    expect(screen.queryByRole("heading", { name: "New cache write" })).not.toBeInTheDocument();
    await act(() => queryClient.cancelQueries({ queryKey: resumeKey, exact: true }, { revert: false }));
    organizationsDescribeIntegration.mockResolvedValueOnce(describeDoneStep("fresh", "Refreshed step"));
    await userEvent.click(await screen.findByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("heading", { name: "Refreshed step" })).toBeVisible();
  });

  it("blocks actions on a stale step and keeps compatible inputs after a refresh", async () => {
    const user = userEvent.setup();
    const response = describeDoneStep("current", "Account");
    Object.assign(response.data.integration.status.setupState, {
      currentStep: { name: "account", type: "INPUTS", inputs: [{ name: "owner", type: "string" }] },
      previousSteps: [{ name: "first" }],
    });
    organizationsDescribeIntegration.mockResolvedValue(response);
    const queryClient = new QueryClient();
    queryClient.setQueryData(resumeKey, response.data.integration);
    renderIntegrationSetup("?integrationId=connection", queryClient);
    await user.type(await screen.findByTestId("string-field-owner"), "acme");
    expect(screen.getByRole("button", { name: "Previous" })).toBeEnabled();

    queryClient.setQueryData(resumeKey, describeDoneStep(undefined, "Unusable step").data.integration);

    const refresh = await screen.findByRole("button", { name: "Refresh step" });
    expect(screen.queryByRole("button", { name: "Previous" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Next" })).not.toBeInTheDocument();
    await user.click(refresh);
    expect(await screen.findByTestId("string-field-owner")).toHaveValue("acme");
    expect(screen.getByRole("button", { name: "Previous" })).toBeEnabled();
  });
});
