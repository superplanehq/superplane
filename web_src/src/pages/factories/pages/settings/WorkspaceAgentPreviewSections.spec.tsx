import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeAll, describe, expect, it, vi } from "bun:test";

import { client } from "@/api-client/client.gen";
import { FEATURE_FACTORY_AS_CODE, FEATURE_WORKSPACE_SKILLS } from "@/lib/experimentalFeatures";

import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import {
  defaultFactoriesFixture,
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_KEY,
} from "../../__fixtures__/factoryPageResponses";
import { WorkspaceDefaultModelSection } from "./WorkspaceDefaultModelSection";

vi.mock("@monaco-editor/react", () => ({
  Editor: () => <div data-testid="monaco-mock" />,
}));

const agentPath = `workspaces/${PRIMARY_FACTORY_KEY}/agent`;
const agentPageFeatures = [FEATURE_WORKSPACE_SKILLS];

describe("workspace agent preview fields", () => {
  beforeAll(() => {
    client.setConfig({ baseUrl: "http://localhost" });
  });

  it("opens the model selector from its label", async () => {
    const user = userEvent.setup();
    render(<WorkspaceDefaultModelSection canUpdate models={[{ value: "claude-sonnet", label: "Claude Sonnet" }]} />);

    expect(screen.getByRole("combobox", { name: "Default model" })).toBeInTheDocument();
    await user.click(screen.getByText("Default model"));

    expect(screen.getByRole("listbox")).toBeInTheDocument();
  });

  it("opens the setup steps editor from the Agent page", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          agentResourcesByFactoryId: { [PRIMARY_FACTORY_ID]: [] },
        }}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    await user.click(await screen.findByTestId("agent-setup-steps-edit", {}, { timeout: 8000 }));
    expect(await screen.findByTestId("agent-setup-steps-editor", {}, { timeout: 8000 })).toBeInTheDocument();
  }, 10000);

  it("shows setup and context cards without the workspace agent experiment", async () => {
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          agentResourcesByFactoryId: { [PRIMARY_FACTORY_ID]: [] },
        }}
        experimentalFeatures={[FEATURE_WORKSPACE_SKILLS]}
      />,
    );

    expect(await screen.findByTestId("factory-settings-agent", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(await screen.findByTestId("agent-setup-steps")).toBeInTheDocument();
    expect(await screen.findByTestId("agent-cross-repo")).toBeInTheDocument();
  }, 10000);

  it("opens GitHub sync setup from the Agent page", async () => {
    const user = userEvent.setup();
    render(<FactoriesHarness pathSuffix={agentPath} experimentalFeatures={[FEATURE_FACTORY_AS_CODE]} />);

    await user.click(await screen.findByRole("button", { name: "Configure sync" }, { timeout: 8000 }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: /YAML.*path/i })).toBeInTheDocument();
  }, 10000);

  it("keeps sync recovery on the Agent page when the experiment is off", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          factories: defaultFactoriesFixture.factories.map((factory) =>
            factory.id === PRIMARY_FACTORY_ID
              ? { ...factory, configurationSource: { enabled: true, status: "failed" } }
              : factory,
          ),
        }}
      />,
    );

    await user.click(await screen.findByRole("button", { name: "Manage sync" }, { timeout: 8000 }));
    await user.click(await screen.findByRole("button", { name: "Sync now" }));
    expect(await screen.findByText("Pending")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Disable sync" })).toBeEnabled();
  }, 10000);

  it("lets workspace readers inspect sync without changing it", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          organizationFleetManagement: { fleets: [], runners: [], readOnly: true },
          factories: defaultFactoriesFixture.factories.map((factory) =>
            factory.id === PRIMARY_FACTORY_ID
              ? {
                  ...factory,
                  configurationSource: {
                    enabled: true,
                    status: "failed",
                    source: { repository: "acme/config", branch: "main", manifestPath: ".superplane/main.yml" },
                  },
                }
              : factory,
          ),
        }}
        experimentalFeatures={[FEATURE_FACTORY_AS_CODE]}
      />,
    );

    const manage = await screen.findByRole("button", { name: "Manage sync" }, { timeout: 8000 });
    await waitFor(() => expect(manage).toBeEnabled());
    await user.click(manage);
    expect(await screen.findByRole("link", { name: ".superplane/main.yml" })).toBeInTheDocument();
    for (const name of ["Sync now", "Edit source", "Disable sync"]) {
      expect(screen.getByRole("button", { name })).toBeDisabled();
    }
  }, 10000);

  for (const suffix of ["setup-steps", "mcp/server-1", "skills/new", "skills/skill-1"]) {
    it(`requires workspace edit permission for the ${suffix} editor`, async () => {
      render(
        <FactoriesHarness
          pathSuffix={`${agentPath}/${suffix}`}
          factoriesFixture={{
            ...defaultFactoriesFixture,
            organizationFleetManagement: { fleets: [], runners: [], readOnly: true },
          }}
          experimentalFeatures={agentPageFeatures}
        />,
      );

      expect(await screen.findByTestId("permission-denied-page", {}, { timeout: 8000 })).toBeInTheDocument();
    }, 10000);
  }

  it("shows load errors when the resource request fails", async () => {
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          failAgentResourcesListForFactoryIds: [PRIMARY_FACTORY_ID],
        }}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    expect(
      await screen.findByText("SuperPlane could not load setup steps. Try again.", {}, { timeout: 8000 }),
    ).toBeInTheDocument();
  }, 10000);

  it("shows a load error in the setup editor when the request fails", async () => {
    render(
      <FactoriesHarness
        pathSuffix={`${agentPath}/setup-steps`}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          failAgentResourcesListForFactoryIds: [PRIMARY_FACTORY_ID],
        }}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    expect(
      await screen.findByText("SuperPlane could not load setup steps. Try again.", {}, { timeout: 8000 }),
    ).toBeInTheDocument();
  }, 10000);
});
