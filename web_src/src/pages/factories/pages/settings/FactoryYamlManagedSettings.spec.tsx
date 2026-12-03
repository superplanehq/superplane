import { client } from "@/api-client/client.gen";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeAll, describe, expect, it } from "bun:test";

import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import { defaultFactoriesFixture, PRIMARY_FACTORY_KEY } from "../../__fixtures__/factoryPageResponses";

function renderPage(path: string, enabled: boolean | undefined, status = "successful") {
  return render(
    <FactoriesHarness
      pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/${path}`}
      factoriesFixture={{
        ...defaultFactoriesFixture,
        factories: defaultFactoriesFixture.factories.map((factory) => ({
          ...factory,
          onboarding: {
            ...factory.onboarding,
            appRepository: "acme/app",
            defaultBranch: "main",
            vcsIntegrationId: "github-1",
          },
          configurationSource:
            enabled === undefined
              ? undefined
              : {
                  enabled,
                  status,
                  source: { repository: "acme/config", branch: "main", manifestPath: ".superplane/main.yml" },
                },
        })),
      }}
    />,
  );
}

describe("YAML-managed factory settings", () => {
  beforeAll(() => client.setConfig({ baseUrl: "http://localhost" }));

  for (const status of ["pending", "successful", "failed"]) {
    it(`keeps the name visible and read-only during ${status} sync while allowing slug and badge edits`, async () => {
      const user = userEvent.setup();
      renderPage("settings/workspace/general", true, status);

      const name = await screen.findByTestId("factory-settings-name");
      expect(name).toHaveValue(defaultFactoriesFixture.factories[0].name);
      expect(name).toBeDisabled();
      const slug = screen.getByTestId("factory-settings-key");
      expect(slug).toBeEnabled();
      await user.clear(slug);
      await user.type(slug, "NEW");
      expect(screen.getByTestId("factory-settings-save")).toBeEnabled();
      expect(screen.getByTestId("factory-settings-name")).toHaveValue(defaultFactoriesFixture.factories[0].name);
      await user.click(screen.getByRole("switch", { name: "Public badge" }));
      expect(await screen.findByRole("switch", { name: "Show cost per merged PR" })).toBeEnabled();
    });
  }

  for (const enabled of [undefined, false]) {
    it(`allows name edits when the configuration source is ${enabled === false ? "disabled" : "absent"}`, async () => {
      const user = userEvent.setup();
      renderPage("settings/workspace/general", enabled);
      const name = await screen.findByTestId("factory-settings-name");
      expect(name).toBeEnabled();
      await user.clear(name);
      await user.type(name, "Updated workspace");
      await user.click(screen.getByTestId("factory-settings-save"));
      expect(await screen.findByTestId("factory-settings-name")).toHaveValue("Updated workspace");
    });
  }

  it("allows repository and connection edits while GitHub sync is enabled", async () => {
    const user = userEvent.setup();
    renderPage("agent", true);
    expect(await screen.findByTestId("agent-cross-repo-add")).toBeEnabled();
    const repositories = within(screen.getByTestId("agent-cross-repo"));
    await user.click(await repositories.findByRole("button", { name: /acme\/app/i }));
    expect(repositories.getByRole("button", { name: "Change repository" })).toBeEnabled();
    await user.click(repositories.getByRole("button", { name: "Change repository" }));
    expect(await screen.findByTestId("agent-primary-repository-picker")).toBeVisible();
    expect(screen.getByTestId("agent-resources-add-connection")).toBeEnabled();
  });

  it("keeps sync controls and repository editing available when disabling sync", async () => {
    const user = userEvent.setup();
    renderPage("agent", true);
    await user.click(await screen.findByRole("button", { name: /^Sync status/ }));
    expect(screen.getByRole("button", { name: "Sync now" })).toBeEnabled();
    await user.click(screen.getByRole("button", { name: "Disable sync" }));
    await waitFor(() => expect(screen.getByTestId("agent-cross-repo-add")).toBeEnabled());
  });
});
