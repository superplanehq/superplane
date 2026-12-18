import { onlineManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { peekIntegrationSetupReturn } from "@/lib/integrationSetupReturn";
import { fetchIntegration, integrationKeys } from "@/hooks/useIntegrations";
import type * as SdkGen from "@/api-client/sdk.gen";
import { unmockedSrc } from "@/test/unmockedModule";

import { useFirstRunGitHubEnterprise } from "./useFirstRunGitHubEnterprise";

const createMutate = vi.hoisted(() => vi.fn());
const nextStepMutate = vi.hoisted(() => vi.fn());
const openRedirectPrompt = vi.hoisted(() => vi.fn());
const describeIntegration = vi.hoisted(() => vi.fn());

vi.mock("@/api-client/sdk.gen", () => ({
  ...unmockedSrc<typeof SdkGen>("api-client/sdk.gen"),
  organizationsCreateIntegration: createMutate,
  organizationsListIntegrations: async () => ({ data: { integrations: [] } }),
  organizationsNextIntegrationSetupStep: nextStepMutate,
  organizationsDescribeIntegration: describeIntegration,
}));

vi.mock("@/lib/integrations", () => ({
  openRedirectPrompt: (...args: unknown[]) => openRedirectPrompt(...args),
}));

const WORKSPACE_GITHUB_SETUP = "/org-1/workspaces/pay-k7m2xqab/settings/organization/integrations/github/setup";
const RETURN_TO = "/org-1/workspaces/pay-k7m2xqab/setup?step=repo";
const LEGACY_INTEGRATIONS = "/org-1/settings/integrations/";
const CREATE_APP_STEP = {
  name: "createApp",
  redirectPrompt: { url: "https://acme.ghe.com/organizations/acme/settings/apps/new" },
};
const describeKey = integrationKeys.integration("org-1", "int-ghe");
const stepChanged = { details: [{ domain: "superplane.com", reason: "SETUP_STEP_CHANGED" }] };

function ownerStep(revision?: string) {
  return { data: { integration: { status: { setupState: { revision, currentStep: { name: "selectOwner" } } } } } };
}

function CurrentPath() {
  const { pathname, search } = useLocation();
  return <span>{`${pathname}${search}`}</span>;
}

function Harness({ integrationId, host }: { integrationId?: string; host?: string }) {
  const [submitting, setSubmitting] = useState(false);
  const { connect, submitOwner, resume, ownerStepReady, retryOwnerStep } = useFirstRunGitHubEnterprise({
    organizationId: "org-1",
    factoryId: "factory-1",
    factoryKey: "pay-k7m2xqab",
    integrationId,
    host,
  });
  return (
    <>
      <button type="button" onClick={() => void connect("acme.ghe.com", RETURN_TO)}>
        connect
      </button>
      <button
        type="button"
        disabled={!ownerStepReady}
        onClick={() => {
          setSubmitting(true);
          void submitOwner("acme", RETURN_TO)
            .catch(() => {})
            .finally(() => setSubmitting(false));
        }}
      >
        submit owner
      </button>
      {submitting && <output>Submitting owner</output>}
      {!ownerStepReady && retryOwnerStep && (
        <button type="button" onClick={retryOwnerStep}>
          Try again
        </button>
      )}
      <button type="button" onClick={() => resume(RETURN_TO)}>
        resume
      </button>
    </>
  );
}

function renderEnterprise(integrationId?: string, host = "acme.ghe.com") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const tree = (id?: string) => (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={["/org-1/workspaces/pay-k7m2xqab/setup"]}>
        <Harness integrationId={id} host={host} />
        <Routes>
          <Route path="*" element={<CurrentPath />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>
  );
  const view = render(tree(integrationId));
  return { ...view, queryClient, selectIntegration: (id?: string) => view.rerender(tree(id)) };
}

async function readyToSubmit() {
  const submit = screen.getByRole("button", { name: "submit owner" });
  await waitFor(() => expect(submit).toBeEnabled());
  return submit;
}

describe("useFirstRunGitHubEnterprise", () => {
  beforeEach(() => {
    sessionStorage.clear();
    window.localStorage.clear();
    createMutate.mockReset();
    nextStepMutate.mockReset();
    openRedirectPrompt.mockReset();
    describeIntegration.mockReset().mockResolvedValue({ data: {} });
  });

  it("creates the connection and stays on onboarding", async () => {
    const user = userEvent.setup();
    createMutate.mockResolvedValue({
      data: { integration: { metadata: { id: "int-ghe" } } },
    });
    renderEnterprise();

    await user.click(screen.getByRole("button", { name: "connect" }));

    await waitFor(() => expect(createMutate).toHaveBeenCalled());
    expect(screen.getByText("/org-1/workspaces/pay-k7m2xqab/setup")).toBeInTheDocument();
    expect(screen.queryByText(new RegExp(WORKSPACE_GITHUB_SETUP))).not.toBeInTheDocument();
    expect(screen.queryByText(new RegExp(LEGACY_INTEGRATIONS))).not.toBeInTheDocument();
  });

  it("opens GitHub from the organization step without leaving onboarding", async () => {
    const user = userEvent.setup();
    describeIntegration.mockResolvedValue(ownerStep("owner-step-revision"));
    nextStepMutate.mockResolvedValue({
      data: { integration: { status: { setupState: { currentStep: CREATE_APP_STEP } } } },
    });
    renderEnterprise("int-ghe");

    await user.click(await readyToSubmit());

    await waitFor(() => expect(openRedirectPrompt).toHaveBeenCalledWith(CREATE_APP_STEP));
    expect(nextStepMutate).toHaveBeenCalledWith(
      expect.objectContaining({
        path: { id: "org-1", integrationId: "int-ghe" },
        body: expect.objectContaining({
          expectedStepRevision: "owner-step-revision",
          inputs: {
            githubLocation: "ghe.com",
            host: "acme.ghe.com",
            ownerType: "Organization",
            owner: "acme",
          },
        }),
      }),
    );
    expect(screen.getByText("/org-1/workspaces/pay-k7m2xqab/setup")).toBeInTheDocument();
    expect(peekIntegrationSetupReturn("org-1")).toBe(RETURN_TO);
  });

  it("reopens GitHub from a pending App create step", async () => {
    const user = userEvent.setup();
    const integration = { status: { setupState: { currentStep: CREATE_APP_STEP } } };
    describeIntegration.mockResolvedValue({ data: { integration } });
    const { queryClient } = renderEnterprise("int-ghe");
    await waitFor(() => expect(queryClient.getQueryData(describeKey)).toEqual(integration));

    await user.click(screen.getByRole("button", { name: "resume" }));

    expect(openRedirectPrompt).toHaveBeenCalledWith(CREATE_APP_STEP);
    expect(screen.queryByText(new RegExp(WORKSPACE_GITHUB_SETUP))).not.toBeInTheDocument();
    expect(peekIntegrationSetupReturn("org-1")).toBe(RETURN_TO);
  });

  it("reloads the integration without opening GitHub after a stale owner submission", async () => {
    const user = userEvent.setup();
    describeIntegration.mockResolvedValueOnce(ownerStep("stale"));
    nextStepMutate.mockRejectedValue(stepChanged);
    renderEnterprise("int-ghe");

    await user.click(await readyToSubmit());

    await waitFor(() => expect(describeIntegration).toHaveBeenCalledTimes(2));
    expect(nextStepMutate).toHaveBeenCalledTimes(1);
    expect(openRedirectPrompt).not.toHaveBeenCalled();
  });

  it("keeps another screen's describe running when an owner conflict arrives after onboarding unmounts", async () => {
    const user = userEvent.setup();
    let rejectSubmission!: (error: typeof stepChanged) => void;
    let resolveDescribe!: (response: ReturnType<typeof ownerStep>) => void;
    const submission = new Promise<never>((_, reject) => (rejectSubmission = reject));
    const otherDescribe = new Promise<ReturnType<typeof ownerStep>>((resolve) => (resolveDescribe = resolve));
    describeIntegration.mockResolvedValueOnce(ownerStep("stale")).mockReturnValueOnce(otherDescribe);
    nextStepMutate.mockReturnValueOnce(submission);
    const { queryClient, unmount } = renderEnterprise("int-ghe");

    await user.click(await readyToSubmit());
    await waitFor(() => expect(nextStepMutate).toHaveBeenCalled());
    unmount();
    const describe = queryClient
      .fetchQuery({ queryKey: describeKey, queryFn: ({ signal }) => fetchIntegration("org-1", "int-ghe", signal) })
      .catch((error: unknown) => error);

    await act(async () => rejectSubmission(stepChanged));
    const fresh = ownerStep("fresh");
    resolveDescribe(fresh);

    expect(await describe).toEqual(fresh.data.integration);
  });

  it.each(["automatic refresh", "Try again", "a live update during recovery", "a live update after failed recovery"])(
    "enables submission when %s confirms the rejected revision is still current",
    async (recovery) => {
      const user = userEvent.setup();
      describeIntegration.mockResolvedValueOnce(ownerStep("current"));
      nextStepMutate.mockRejectedValueOnce(stepChanged);
      if (recovery === "Try again" || recovery === "a live update after failed recovery") {
        describeIntegration.mockResolvedValueOnce({ data: {} });
      } else if (recovery === "a live update during recovery") {
        describeIntegration.mockReturnValueOnce(new Promise(() => {}));
      }
      describeIntegration.mockResolvedValue(ownerStep("current"));
      const { queryClient } = renderEnterprise("int-ghe");

      const submit = await readyToSubmit();
      await user.click(submit);
      await waitFor(() => expect(describeIntegration).toHaveBeenCalledTimes(2));
      if (recovery === "Try again") {
        expect(submit).toBeDisabled();
        await user.click(await screen.findByRole("button", { name: "Try again" }));
      } else if (recovery === "a live update after failed recovery") {
        await screen.findByRole("button", { name: "Try again" });
        await act(async () => {
          queryClient.setQueryData(describeKey, ownerStep("current").data.integration);
        });
        expect(submit).toBeDisabled();
        await act(async () => queryClient.invalidateQueries({ queryKey: describeKey, exact: true }));
      } else if (recovery === "a live update during recovery") {
        await act(async () => queryClient.invalidateQueries({ queryKey: describeKey, exact: true }));
      }
      await readyToSubmit();

      await user.click(submit);
      await waitFor(() => expect(nextStepMutate).toHaveBeenCalledTimes(2));
      expect(nextStepMutate).toHaveBeenLastCalledWith(
        expect.objectContaining({ body: expect.objectContaining({ expectedStepRevision: "current" }) }),
      );
    },
  );

  it("accepts the same revision when another screen confirms it while onboarding has no integration selected", async () => {
    const user = userEvent.setup();
    describeIntegration.mockResolvedValueOnce(ownerStep("current"));
    nextStepMutate.mockRejectedValueOnce(stepChanged);
    const { queryClient, selectIntegration } = renderEnterprise("int-ghe");

    const submit = await readyToSubmit();
    await user.click(submit);
    await screen.findByRole("button", { name: "Try again" });
    expect(submit).toBeDisabled();

    selectIntegration();
    describeIntegration.mockResolvedValueOnce(ownerStep("current"));
    await act(async () => {
      await queryClient.fetchQuery({
        queryKey: describeKey,
        queryFn: ({ signal }) => fetchIntegration("org-1", "int-ghe", signal),
      });
    });
    selectIntegration("int-ghe");

    expect(submit).toBeEnabled();
  });

  it("keeps a cached owner step usable after an empty describe until the server rejects its revision", async () => {
    const user = userEvent.setup();
    describeIntegration.mockResolvedValueOnce(ownerStep("stale"));
    nextStepMutate.mockRejectedValue(stepChanged);
    const { queryClient } = renderEnterprise("int-ghe");

    const submit = await readyToSubmit();
    await act(async () => queryClient.invalidateQueries({ queryKey: describeKey, exact: true }));
    expect(submit).toBeEnabled();
    await user.click(submit);
    await waitFor(() => expect(describeIntegration).toHaveBeenCalledTimes(3));
    expect(submit).toBeDisabled();

    describeIntegration.mockResolvedValue(ownerStep("fresh"));
    await act(async () => queryClient.invalidateQueries({ queryKey: describeKey, exact: true }));
    await readyToSubmit();
  });

  it("releases the owner submission and keeps the rejected revision blocked offline", async () => {
    const user = userEvent.setup();
    describeIntegration.mockResolvedValueOnce(ownerStep("stale")).mockRejectedValue(new Error("Network unavailable"));
    nextStepMutate.mockImplementationOnce(async () => {
      onlineManager.setOnline(false);
      throw stepChanged;
    });
    const { unmount } = renderEnterprise("int-ghe");

    try {
      const submit = await readyToSubmit();
      await user.click(submit);
      await waitFor(() => expect(screen.queryByText("Submitting owner")).toBeNull());
      expect(submit).toBeDisabled();
    } finally {
      unmount();
      onlineManager.setOnline(true);
    }
  });

  it("keeps a pending owner step on onboarding", async () => {
    const user = userEvent.setup();
    describeIntegration.mockResolvedValue(ownerStep());
    renderEnterprise("int-ghe");

    await user.click(screen.getByRole("button", { name: "resume" }));

    expect(openRedirectPrompt).not.toHaveBeenCalled();
    expect(screen.getByText("/org-1/workspaces/pay-k7m2xqab/setup")).toBeInTheDocument();
  });
});
