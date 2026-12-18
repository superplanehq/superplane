import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { peekIntegrationSetupReturn } from "@/lib/integrationSetupReturn";
import { EmptyIntegrationDescribeError } from "@/hooks/useIntegrations";
import type * as IntegrationsModule from "@/hooks/useIntegrations";
import { unmockedSrc } from "@/test/unmockedModule";

import { useFirstRunGitHubEnterprise } from "./useFirstRunGitHubEnterprise";

const createMutate = vi.hoisted(() => vi.fn());
const nextStepMutate = vi.hoisted(() => vi.fn());
const openRedirectPrompt = vi.hoisted(() => vi.fn());
const connected = vi.hoisted(() => ({ data: [] as Array<{ metadata?: { id?: string; name?: string } }> }));
const described = vi.hoisted(() => ({
  data: null as {
    status?: {
      state?: string;
      setupState?: { revision?: string; currentStep?: { name?: string; redirectPrompt?: { url?: string } } };
    };
  } | null,
  error: null as Error | null,
  get isError() {
    return this.error !== null;
  },
  refetch: vi.fn(),
}));

vi.mock("@/hooks/useIntegrations", () => ({
  ...unmockedSrc<typeof IntegrationsModule>("hooks/useIntegrations"),
  useCreateIntegration: () => ({ mutateAsync: createMutate }),
  useConnectedIntegrations: () => connected,
  useNextIntegrationSetupStep: () => ({ mutateAsync: nextStepMutate }),
  useIntegration: () => described,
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

function CurrentPath() {
  const { pathname, search } = useLocation();
  return <span>{`${pathname}${search}`}</span>;
}

function Harness({ integrationId, host }: { integrationId?: string; host?: string }) {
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
        onClick={() => void submitOwner("acme", RETURN_TO).catch(() => {})}
      >
        submit owner
      </button>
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
  const view = () => (
    <MemoryRouter initialEntries={["/org-1/workspaces/pay-k7m2xqab/setup"]}>
      <Harness integrationId={integrationId} host={host} />
      <Routes>
        <Route path="*" element={<CurrentPath />} />
      </Routes>
    </MemoryRouter>
  );
  const { rerender } = render(view());
  return () => rerender(view());
}

describe("useFirstRunGitHubEnterprise", () => {
  beforeEach(() => {
    sessionStorage.clear();
    window.localStorage.clear();
    createMutate.mockReset();
    nextStepMutate.mockReset();
    openRedirectPrompt.mockReset();
    connected.data = [];
    described.data = null;
    described.error = null;
    described.refetch.mockReset().mockResolvedValue({ isSuccess: false });
  });

  it("creates the connection and stays on onboarding", async () => {
    const user = userEvent.setup();
    createMutate.mockResolvedValue({
      data: { integration: { metadata: { id: "int-ghe" } } },
    });
    renderEnterprise();

    await user.click(screen.getByRole("button", { name: "connect" }));

    expect(createMutate).toHaveBeenCalled();
    expect(screen.getByText("/org-1/workspaces/pay-k7m2xqab/setup")).toBeInTheDocument();
    expect(screen.queryByText(new RegExp(WORKSPACE_GITHUB_SETUP))).not.toBeInTheDocument();
    expect(screen.queryByText(new RegExp(LEGACY_INTEGRATIONS))).not.toBeInTheDocument();
  });

  it("opens GitHub from the organization step without leaving onboarding", async () => {
    const user = userEvent.setup();
    described.data = {
      status: { setupState: { revision: "owner-step-revision", currentStep: { name: "selectOwner" } } },
    };
    nextStepMutate.mockResolvedValue({
      data: { integration: { status: { setupState: { currentStep: CREATE_APP_STEP } } } },
    });
    renderEnterprise("int-ghe");

    await user.click(screen.getByRole("button", { name: "submit owner" }));

    expect(nextStepMutate).toHaveBeenCalledWith({
      integrationId: "int-ghe",
      expectedStepRevision: "owner-step-revision",
      inputs: {
        githubLocation: "ghe.com",
        host: "acme.ghe.com",
        ownerType: "Organization",
        owner: "acme",
      },
    });
    expect(openRedirectPrompt).toHaveBeenCalledWith(CREATE_APP_STEP);
    expect(screen.getByText("/org-1/workspaces/pay-k7m2xqab/setup")).toBeInTheDocument();
    expect(peekIntegrationSetupReturn("org-1")).toBe(RETURN_TO);
  });

  it("reopens GitHub from a pending App create step", async () => {
    const user = userEvent.setup();
    described.data = { status: { setupState: { currentStep: CREATE_APP_STEP } } };
    renderEnterprise("int-ghe");

    await user.click(screen.getByRole("button", { name: "resume" }));

    expect(openRedirectPrompt).toHaveBeenCalledWith(CREATE_APP_STEP);
    expect(screen.queryByText(new RegExp(WORKSPACE_GITHUB_SETUP))).not.toBeInTheDocument();
    expect(peekIntegrationSetupReturn("org-1")).toBe(RETURN_TO);
  });

  it("reloads the integration without opening GitHub after a stale owner submission", async () => {
    const user = userEvent.setup();
    described.data = {
      status: { setupState: { revision: "stale", currentStep: { name: "selectOwner" } } },
    };
    nextStepMutate.mockRejectedValue({ details: [{ domain: "superplane.com", reason: "SETUP_STEP_CHANGED" }] });
    renderEnterprise("int-ghe");

    await user.click(screen.getByRole("button", { name: "submit owner" }));

    expect(described.refetch).toHaveBeenCalledTimes(1);
    expect(nextStepMutate).toHaveBeenCalledTimes(1);
    expect(openRedirectPrompt).not.toHaveBeenCalled();
  });

  it.each(["automatic refresh", "Try again"])(
    "enables submission when %s confirms the rejected revision is still current",
    async (recovery) => {
      const user = userEvent.setup();
      described.data = {
        status: { setupState: { revision: "current", currentStep: { name: "selectOwner" } } },
      };
      nextStepMutate.mockRejectedValueOnce({ details: [{ domain: "superplane.com", reason: "SETUP_STEP_CHANGED" }] });
      if (recovery === "Try again") {
        described.refetch.mockRejectedValueOnce(new EmptyIntegrationDescribeError());
      }
      described.refetch.mockResolvedValueOnce({ isSuccess: true, data: described.data });
      renderEnterprise("int-ghe");

      const submit = screen.getByRole("button", { name: "submit owner" });
      await user.click(submit);
      if (recovery === "Try again") {
        expect(submit).toBeDisabled();
        await user.click(screen.getByRole("button", { name: "Try again" }));
      }
      expect(submit).toBeEnabled();

      await user.click(submit);
      expect(nextStepMutate).toHaveBeenCalledTimes(2);
      expect(nextStepMutate).toHaveBeenLastCalledWith(expect.objectContaining({ expectedStepRevision: "current" }));
    },
  );

  it("keeps a cached owner step usable after an empty describe until the server rejects its revision", async () => {
    const user = userEvent.setup();
    described.data = {
      status: { setupState: { revision: "stale", currentStep: { name: "selectOwner" } } },
    };
    described.error = new EmptyIntegrationDescribeError();
    nextStepMutate.mockRejectedValue({ details: [{ domain: "superplane.com", reason: "SETUP_STEP_CHANGED" }] });
    const rerender = renderEnterprise("int-ghe");

    const submit = screen.getByRole("button", { name: "submit owner" });
    expect(submit).toBeEnabled();
    await user.click(submit);

    expect(described.refetch).toHaveBeenCalledTimes(1);
    expect(submit).toBeDisabled();

    described.error = null;
    described.data = {
      status: { setupState: { revision: "fresh", currentStep: { name: "selectOwner" } } },
    };
    rerender();
    expect(submit).toBeEnabled();
  });

  it("keeps a pending owner step on onboarding", async () => {
    const user = userEvent.setup();
    described.data = { status: { setupState: { currentStep: { name: "selectOwner" } } } };
    renderEnterprise("int-ghe");

    await user.click(screen.getByRole("button", { name: "resume" }));

    expect(openRedirectPrompt).not.toHaveBeenCalled();
    expect(screen.getByText("/org-1/workspaces/pay-k7m2xqab/setup")).toBeInTheDocument();
  });
});
