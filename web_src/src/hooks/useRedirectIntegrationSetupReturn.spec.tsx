import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "bun:test";
import { MemoryRouter, Outlet, Route, Routes, useSearchParams } from "react-router";

import { peekIntegrationSetupReturn, rememberIntegrationSetupReturn } from "@/lib/integrationSetupReturn";
import { useRedirectIntegrationSetupReturn } from "./useRedirectIntegrationSetupReturn";

const ORGANIZATION_ID = "org-1";
const SETUP_PATH = "/org-1/workspaces/APP/setup?step=vcs&pick=newest";
const CLI_SETUP_PATH = "/cli/workspace-onboarding/89a01aa0-6884-4eaa-837b-34f8c6377b71";

function SetupLanding() {
  const [searchParams] = useSearchParams();
  return (
    <div>
      workspace setup
      {searchParams.toString() ? <span>{searchParams.toString()}</span> : null}
    </div>
  );
}

function ProviderReturnGuard({ routeOrganizationId = ORGANIZATION_ID }: { routeOrganizationId?: string }) {
  useRedirectIntegrationSetupReturn(routeOrganizationId, ORGANIZATION_ID);
  return <Outlet />;
}

function renderAt(path: string, routeOrganizationId = ORGANIZATION_ID) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route element={<ProviderReturnGuard routeOrganizationId={routeOrganizationId} />}>
          <Route
            path="/:organizationId/settings/integrations/:integrationId"
            element={<div>integration details</div>}
          />
          <Route path="/org-1/workspaces/APP/setup" element={<SetupLanding />} />
        </Route>
        <Route path={CLI_SETUP_PATH} element={<div>CLI workspace setup</div>} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("useRedirectIntegrationSetupReturn", () => {
  afterEach(() => {
    window.localStorage.clear();
    window.sessionStorage.clear();
  });

  it("resumes the pending CLI setup after OpenRouter authorization", async () => {
    rememberIntegrationSetupReturn(ORGANIZATION_ID, CLI_SETUP_PATH, "openrouter-1");

    renderAt("/org-1/settings/integrations/openrouter-1");

    expect(await screen.findByText("CLI workspace setup")).toBeInTheDocument();
    expect(peekIntegrationSetupReturn(ORGANIZATION_ID)).toBeNull();
  });

  it("returns a GitHub provider callback to workspace setup before settings can redirect", async () => {
    rememberIntegrationSetupReturn(ORGANIZATION_ID, SETUP_PATH);
    expect(peekIntegrationSetupReturn(ORGANIZATION_ID)).toBe(SETUP_PATH);

    renderAt("/org-1/settings/integrations/github-connection");

    expect(await screen.findByText("workspace setup")).toBeInTheDocument();
    expect(screen.queryByText("integration details")).not.toBeInTheDocument();
    expect(peekIntegrationSetupReturn(ORGANIZATION_ID)).toBeNull();
  });

  it("does not consume the return while the URL still uses the organization UID", () => {
    rememberIntegrationSetupReturn(ORGANIZATION_ID, SETUP_PATH);

    renderAt("/organization-uid/settings/integrations/github-connection", "organization-uid");

    expect(screen.getByText("integration details")).toBeInTheDocument();
    expect(screen.queryByText("workspace setup")).not.toBeInTheDocument();
    expect(peekIntegrationSetupReturn(ORGANIZATION_ID)).toBe(SETUP_PATH);
  });

  it("forwards a GitHub install request onto the stored return path", async () => {
    rememberIntegrationSetupReturn(ORGANIZATION_ID, SETUP_PATH);

    renderAt("/org-1/settings/integrations/github-connection?githubSetup=request");

    expect(await screen.findByText("workspace setup")).toBeInTheDocument();
    expect(screen.getByText(/githubSetup=request/)).toBeInTheDocument();
  });

  it("keeps the hosted-install picker on integration settings", async () => {
    rememberIntegrationSetupReturn(ORGANIZATION_ID, SETUP_PATH);

    renderAt("/org-1/settings/integrations/github-connection?setupStay=1");

    expect(await screen.findByText("integration details")).toBeInTheDocument();
    expect(screen.queryByText("workspace setup")).not.toBeInTheDocument();
  });
});
