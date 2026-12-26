import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import type * as SdkGen from "@/api-client/sdk.gen";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { unmockedSrc } from "@/test/unmockedModule";
import { IntegrationSetup } from ".";

const { integrationsListIntegrations, organizationsDescribeIntegration, organizationsListIntegrations } = vi.hoisted(
  () => ({
    integrationsListIntegrations: vi.fn(),
    organizationsDescribeIntegration: vi.fn(),
    organizationsListIntegrations: vi.fn(),
  }),
);

vi.mock("@/api-client/sdk.gen", () => {
  const actual = unmockedSrc<typeof SdkGen>("api-client/sdk.gen");
  return {
    ...actual,
    integrationsListIntegrations,
    organizationsDescribeIntegration,
    organizationsListIntegrations,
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
});

describe("GitHub App setup redirects", () => {
  it.each(["createApp", "installApp"])("opens the refreshed %s prompt from a stale creation step", async (stepName) => {
    const creationURL = "https://github.com/organizations/acme/settings/apps/new";
    const installURL = "https://github.com/apps/acme/installations/new?state=install-state";
    const describeStep = (name: string, redirectPrompt: { url: string; method: string; formFields?: object }) => ({
      data: {
        integration: {
          metadata: { id: "github-1", integrationName: "github" },
          status: {
            state: "pending",
            setupState: { currentStep: { type: "REDIRECT_PROMPT", label: "GitHub App setup", name, redirectPrompt } },
          },
        },
      },
    });
    organizationsDescribeIntegration
      .mockResolvedValueOnce(
        describeStep("createApp", { url: creationURL, method: "POST", formFields: { state: "consumed-state" } }),
      )
      .mockResolvedValueOnce(
        stepName === "installApp"
          ? describeStep("installApp", { url: installURL, method: "GET" })
          : describeStep("createApp", { url: creationURL, method: "POST", formFields: { state: "renewed-state" } }),
      );
    const navigate = vi.fn();
    const submit = vi.fn();
    const popup = { document, location: { replace: navigate }, close: vi.fn() };
    const open = vi.spyOn(window, "open").mockReturnValue(popup as unknown as Window);
    const formSubmit = vi.spyOn(HTMLFormElement.prototype, "submit").mockImplementation(function (
      this: HTMLFormElement,
    ) {
      submit(new FormData(this).get("state"));
    });
    try {
      renderIntegrationSetup("?integrationId=github-1");
      await screen.findByRole("heading", { name: "GitHub App setup" });
      const button = await screen.findByRole("button", { name: "Continue" });
      fireEvent.click(button);

      if (stepName === "installApp") {
        await waitFor(() => expect(navigate).toHaveBeenCalledWith(installURL));
        expect(submit).not.toHaveBeenCalled();
      } else {
        await waitFor(() => expect(submit).toHaveBeenCalledWith("renewed-state"));
      }
      expect(submit).not.toHaveBeenCalledWith("consumed-state");
    } finally {
      formSubmit.mockRestore();
      open.mockRestore();
    }
  });
});
