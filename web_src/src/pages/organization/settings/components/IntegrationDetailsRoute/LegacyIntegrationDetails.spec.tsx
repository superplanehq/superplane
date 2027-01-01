import type { OrganizationsIntegration } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { ConfigureIntegrationDialog } from "@/ui/ConfigureIntegrationDialog";
import { TooltipProvider } from "@/ui/tooltip";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";
import { MemoryRouter, Route, Routes } from "react-router";
import { IntegrationDetailsRoute } from ".";

let canUpdate = true;
vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({
    canAct: (resource: string, action: string) => resource === "integrations" && action === "update" && canUpdate,
    isLoading: false,
  }),
}));

const unavailable: OrganizationsIntegration = {
  metadata: { id: "integration-1", name: "Private GitHub", integrationName: "github" },
  status: { legacySetup: true, state: "pending", githubAppSetupRestartNeeded: true },
};

function withForm(state: string, expiresAt = new Date(Date.now() + 60_000).toISOString()): OrganizationsIntegration {
  return {
    ...unavailable,
    status: {
      ...unavailable.status,
      githubAppSetupRestartNeeded: false,
      browserAction: {
        url: "https://github.com/settings/apps/new",
        method: "POST",
        formFields: { manifest: "{}", state },
        expiresAt,
      },
    },
  };
}

const originalClientConfig = client.getConfig();
let integration = unavailable;
let restart: (request: Request) => Promise<Response>;
let describeStatus: number;

function renderDetails() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <TooltipProvider>
        <MemoryRouter initialEntries={["/org-1/settings/integrations/integration-1"]}>
          <Routes>
            <Route
              path="/:organizationId/settings/integrations/:integrationId"
              element={<IntegrationDetailsRoute organizationId="org-1" />}
            />
          </Routes>
        </MemoryRouter>
      </TooltipProvider>
    </QueryClientProvider>,
  );
}

describe("Legacy private GitHub App setup", () => {
  beforeEach(() => {
    integration = unavailable;
    describeStatus = 200;
    canUpdate = true;
    restart = async () => Response.json({}, { status: 500 });
    client.setConfig({
      baseUrl: "http://localhost",
      fetch: async (input) => {
        const request = input instanceof Request ? input : new Request(String(input));
        if (request.url.endsWith("/organizations/org-1/integrations/integration-1")) {
          return request.method === "PATCH"
            ? restart(request)
            : Response.json(
                { integration: describeStatus === 200 ? integration : undefined },
                { status: describeStatus },
              );
        }
        if (request.url.endsWith("/integrations")) {
          return Response.json({ integrations: [{ name: "github", label: "GitHub" }] });
        }
        return Response.json({}, { status: 404 });
      },
    });
  });
  afterEach(() => {
    client.setConfig({ ...originalClientConfig, fetch: originalClientConfig.fetch });
    vi.restoreAllMocks();
  });

  it("restarts unavailable setup and submits only the new form when asked", async () => {
    const submitted = vi.fn();
    vi.spyOn(HTMLFormElement.prototype, "submit").mockImplementation(function (this: HTMLFormElement) {
      submitted(new FormData(this).get("state"));
      this.remove();
    });
    restart = async (request) => {
      expect(await request.json()).toEqual({ restartGithubAppSetup: true });
      integration = withForm("new-form");
      return Response.json({ integration });
    };
    renderDetails();

    fireEvent.click(await screen.findByRole("button", { name: "Restart GitHub App setup" }));
    const open = await screen.findByRole("button", { name: "Open GitHub" });
    expect(submitted).not.toHaveBeenCalled();
    fireEvent.click(open);
    await waitFor(() => expect(submitted).toHaveBeenCalledWith("new-form"));
  });

  it("does not offer a restart without permission", async () => {
    canUpdate = false;
    renderDetails();

    await screen.findByText("This GitHub App setup cannot continue.");
    expect(screen.queryByRole("button", { name: "Restart GitHub App setup" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Open GitHub" })).not.toBeInTheDocument();
  });

  it("shows the new form from a successful restart even when the detail read fails", async () => {
    restart = async () => {
      describeStatus = 500;
      return Response.json({ integration: withForm("new-form") });
    };
    renderDetails();

    fireEvent.click(await screen.findByRole("button", { name: "Restart GitHub App setup" }));
    await screen.findByRole("button", { name: "Open GitHub" });
    expect(screen.queryByRole("button", { name: "Restart GitHub App setup" })).not.toBeInTheDocument();
  });

  it("shows that the integration is missing when checking the form returns 404", async () => {
    integration = withForm("old-form");
    renderDetails();

    const open = await screen.findByRole("button", { name: "Open GitHub" });
    describeStatus = 404;
    fireEvent.click(open);

    await screen.findByText("Integration not found");
    expect(screen.queryByRole("button", { name: "Open GitHub" })).not.toBeInTheDocument();
  });

  it.each([true, false])(
    "recovers from an invalidated form in the configuration dialog (can update: %s)",
    async (allowed) => {
      integration = withForm("old-form");
      canUpdate = allowed;
      const submitted = vi.spyOn(HTMLFormElement.prototype, "submit").mockImplementation(() => {});
      restart = async (request) => {
        expect(await request.json()).toEqual({ restartGithubAppSetup: true });
        return Response.json({ integration: withForm("new-form") });
      };
      render(
        <QueryClientProvider client={new QueryClient()}>
          <MemoryRouter>
            <ConfigureIntegrationDialog organizationId="org-1" integrationId="integration-1" onClose={() => {}} />
          </MemoryRouter>
        </QueryClientProvider>,
      );

      const open = await screen.findByRole("button", { name: "Open GitHub" });
      integration = unavailable;
      fireEvent.click(open);

      await waitFor(() => expect(screen.queryByRole("button", { name: "Open GitHub" })).not.toBeInTheDocument());
      expect(submitted).not.toHaveBeenCalled();
      expect(screen.queryByRole("link", { name: "Open integration page" })).not.toBeInTheDocument();
      if (allowed) {
        fireEvent.click(screen.getByRole("button", { name: "Restart GitHub App setup" }));
        expect(await screen.findByRole("button", { name: "Open GitHub" })).toBeVisible();
      } else {
        expect(screen.queryByRole("button", { name: "Restart GitHub App setup" })).not.toBeInTheDocument();
      }
    },
  );

  it("does not submit a cached form after another session restarts setup", async () => {
    integration = withForm("old-form");
    const submitted = vi.spyOn(HTMLFormElement.prototype, "submit").mockImplementation(() => {});
    renderDetails();

    const open = await screen.findByRole("button", { name: "Open GitHub" });
    integration = unavailable;
    fireEvent.click(open);

    await screen.findByRole("button", { name: "Restart GitHub App setup" });
    expect(submitted).not.toHaveBeenCalled();
  });

  it("offers restart when the form expires on the open page", async () => {
    integration = withForm("expiring-form", new Date(Date.now() + 500).toISOString());
    renderDetails();

    await screen.findByRole("button", { name: "Open GitHub" });
    await screen.findByRole("button", { name: "Restart GitHub App setup" });
    expect(screen.queryByRole("button", { name: "Open GitHub" })).not.toBeInTheDocument();
  });
});
