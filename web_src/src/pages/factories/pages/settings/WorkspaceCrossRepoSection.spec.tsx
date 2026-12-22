import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeAll, describe, expect, it, vi } from "bun:test";

import { client } from "@/api-client/client.gen";
import { FEATURE_WORKSPACE_SKILLS } from "@/lib/experimentalFeatures";

import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import {
  defaultFactoriesFixture,
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_KEY,
} from "../../__fixtures__/factoryPageResponses";
import {
  CONNECTED_SETUP_INTEGRATIONS,
  GITHUB_CONNECTION_ID,
  SETUP_ANSWERS,
  factoriesFixtureWithSetupAnswers,
} from "../../__fixtures__/setupStoryFixtures";
import { RepositoryPicker } from "../onboarding/onboardingSteps";
import { AGENT_RESOURCES_COPY } from "./agentResourceCopy";

const agentPath = `workspaces/${PRIMARY_FACTORY_KEY}/agent`;
const agentPageFeatures = [FEATURE_WORKSPACE_SKILLS];

function primaryRepositoryHarness() {
  return (
    <FactoriesHarness
      pathSuffix={agentPath}
      factoriesFixture={factoriesFixtureWithSetupAnswers({ ...SETUP_ANSWERS.repository, defaultBranch: "main" })}
      orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
      experimentalFeatures={agentPageFeatures}
    />
  );
}

function captureRepositoryUpdates() {
  const originalFetch = globalThis.fetch.bind(globalThis);
  const bodies: Array<{ repository?: string; defaultBranch?: string; retargetTasks?: boolean }> = [];
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = input instanceof Request ? input.url : input instanceof URL ? input.href : input;
    const method = (init?.method ?? (input instanceof Request ? input.method : "GET")).toUpperCase();
    if (method === "PATCH" && url.includes("/repository")) {
      const raw =
        typeof init?.body === "string" ? init.body : input instanceof Request ? await input.clone().text() : "";
      if (raw) bodies.push(JSON.parse(raw) as (typeof bodies)[number]);
    }
    return originalFetch(input, init);
  });
  return { bodies, restore: () => vi.unstubAllGlobals() };
}

describe("cross-repo context picker", () => {
  beforeAll(() => {
    client.setConfig({ baseUrl: "http://localhost" });
  });

  it("explains how to expand the repository list", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.vcs)}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    await user.click(await screen.findByTestId("agent-cross-repo-add", {}, { timeout: 8000 }));
    expect(await screen.findByTestId("agent-cross-repo-picker", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: AGENT_RESOURCES_COPY.crossRepoGrantGitHub })).toBeInTheDocument();
    expect(screen.getByText(AGENT_RESOURCES_COPY.crossRepoMissingHint)).toBeInTheDocument();
    expect(screen.getByText(AGENT_RESOURCES_COPY.crossRepoMissingQuestion)).toBeInTheDocument();
  }, 10000);

  it("says no match only when a search filters everything out", async () => {
    const user = userEvent.setup();
    render(<RepositoryPicker host="github" repos={["acme/api", "acme/web"]} selectedRepo={null} onSelect={() => {}} />);

    await user.type(screen.getByRole("textbox", { name: "Search repositories" }), "zzz-no-such-repo");
    expect(await screen.findByText("No matching repositories.", {}, { timeout: 8000 })).toBeInTheDocument();
  }, 15000);

  it("says unavailable when the catalog itself is empty", async () => {
    render(<RepositoryPicker host="github" repos={[]} selectedRepo={null} onSelect={() => {}} />);

    expect(await screen.findByText("No repositories available.", {}, { timeout: 8000 })).toBeInTheDocument();
    expect(screen.queryByText("No matching repositories.")).not.toBeInTheDocument();
  }, 15000);

  it("opens GitHub access without an error when the list is empty", async () => {
    const user = userEvent.setup();
    const opened: string[] = [];
    vi.spyOn(window, "open").mockImplementation(((url?: string | URL) => {
      opened.push(String(url));
      return null;
    }) as typeof window.open);
    try {
      render(
        <FactoriesHarness
          pathSuffix={agentPath}
          factoriesFixture={{
            ...factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.vcs),
            agentResourcesByFactoryId: {},
          }}
          orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
          experimentalFeatures={agentPageFeatures}
        />,
      );

      await user.click(await screen.findByTestId("agent-cross-repo-add", {}, { timeout: 8000 }));
      await user.click(
        await screen.findByRole("button", { name: AGENT_RESOURCES_COPY.crossRepoGrantGitHub }, { timeout: 8000 }),
      );

      await waitFor(() => expect(opened.length).toBeGreaterThan(0), { timeout: 8000 });
      expect(screen.queryByText(/could not open/)).not.toBeInTheDocument();
    } finally {
      vi.restoreAllMocks();
    }
  }, 15000);

  it("hides the workspace repository from the add list", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.repository)}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    await user.click(await screen.findByTestId("agent-cross-repo-add", {}, { timeout: 8000 }));
    const picker = await screen.findByTestId("agent-cross-repo-picker", {}, { timeout: 8000 });
    expect(await within(picker).findByRole("option", { name: /^acme\/web$/ }, { timeout: 8000 })).toBeInTheDocument();
    expect(within(picker).queryByRole("option", { name: /^acme\/api$/ })).not.toBeInTheDocument();
  }, 15000);

  it("lists repositories from the Enterprise connection even when setup saved repository IDs", async () => {
    const user = userEvent.setup();
    const fixture = factoriesFixtureWithSetupAnswers({
      ...SETUP_ANSWERS.repository,
      vcsProvider: "github",
      appRepositoryId: "42",
      backlogRepositoryId: "42",
    });
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{ ...fixture, githubOnboarding: { repositories: [{ fullName: "public/catalog-repo" }] } }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS.map((integration) =>
          integration.metadata.integrationName === "github"
            ? { ...integration, spec: { configuration: { host: "acme.ghe.com" } } }
            : integration,
        )}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    await user.click(await screen.findByTestId("agent-cross-repo-add", {}, { timeout: 8000 }));
    const picker = await screen.findByTestId("agent-cross-repo-picker");
    expect(await within(picker).findByRole("option", { name: "acme/web" })).toBeInTheDocument();
    expect(within(picker).queryByRole("option", { name: "public/catalog-repo" })).not.toBeInTheDocument();
    expect(
      within(picker).queryByRole("button", { name: AGENT_RESOURCES_COPY.crossRepoGrantGitHub }),
    ).not.toBeInTheDocument();
  }, 15000);

  it("retries a failed repository list when GitHub can also grant access", async () => {
    const user = userEvent.setup();
    const previousFetch = client.getConfig().fetch;
    let failList = true;
    client.setConfig({
      fetch: (input, init) => {
        const request = new Request(input, init);
        if (failList && new URL(request.url).pathname.endsWith(`/integrations/${GITHUB_CONNECTION_ID}/resources`)) {
          return Promise.resolve(Response.json({ message: "Repository list failed" }, { status: 500 }));
        }
        return globalThis.fetch(request);
      },
    });
    try {
      render(
        <FactoriesHarness
          pathSuffix={agentPath}
          factoriesFixture={factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.vcs)}
          orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
          experimentalFeatures={agentPageFeatures}
        />,
      );
      await user.click(await screen.findByTestId("agent-cross-repo-add"));
      const picker = within(await screen.findByTestId("agent-cross-repo-picker"));
      await picker.findByRole("button", { name: AGENT_RESOURCES_COPY.crossRepoGrantGitHub });
      await picker.findByText(AGENT_RESOURCES_COPY.crossRepoLoadError);
      failList = false;
      await user.click(picker.getByRole("button", { name: "Retry repository list" }));
      expect(await picker.findByRole("textbox", { name: "Search repositories" })).toBeInTheDocument();
    } finally {
      client.setConfig({ fetch: previousFetch });
    }
  });

  it.each(["42", "0"])(
    "handles a pending and failed GitHub lookup with repository ID %s",
    async (repositoryId) => {
      const user = userEvent.setup();
      const previousFetch = client.getConfig().fetch;
      let recoverLookup = false;
      let failLookup!: () => void;
      const lookup = new Promise<Response>((resolve) => {
        failLookup = () => resolve(Response.json({ message: "Integration lookup failed" }, { status: 500 }));
      });
      client.setConfig({
        fetch: (input, init) => {
          const request = new Request(input, init);
          if (
            !recoverLookup &&
            request.url.endsWith(`/integrations/${GITHUB_CONNECTION_ID}`) &&
            request.method === "GET"
          ) {
            return lookup;
          }
          return globalThis.fetch(request);
        },
      });
      try {
        const fixture = factoriesFixtureWithSetupAnswers({
          ...SETUP_ANSWERS.repository,
          appRepositoryId: repositoryId,
        });
        render(
          <FactoriesHarness
            pathSuffix={agentPath}
            factoriesFixture={fixture}
            orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
            experimentalFeatures={agentPageFeatures}
          />,
        );

        await user.click(await screen.findByTestId("agent-cross-repo-add"));
        const picker = within(await screen.findByTestId("agent-cross-repo-picker"));
        if (repositoryId === "0") {
          expect(await picker.findByRole("option", { name: "acme/web" })).toBeInTheDocument();
          failLookup();
          return;
        }
        expect(await picker.findByText(AGENT_RESOURCES_COPY.crossRepoLoading)).toBeInTheDocument();
        expect(picker.queryByRole("option")).not.toBeInTheDocument();

        failLookup();
        expect(await picker.findByText(AGENT_RESOURCES_COPY.crossRepoLoadError)).toBeInTheDocument();
        expect(
          picker.queryByRole("button", { name: AGENT_RESOURCES_COPY.crossRepoGrantGitHub }),
        ).not.toBeInTheDocument();
        expect(picker.queryByRole("option")).not.toBeInTheDocument();
        expect(picker.queryByText("No repositories available.")).not.toBeInTheDocument();
        recoverLookup = true;
        await user.click(picker.getByRole("button", { name: "Retry repository list" }));
        expect(await picker.findByRole("textbox", { name: "Search repositories" })).toBeInTheDocument();
      } finally {
        client.setConfig({ fetch: previousFetch });
      }
    },
    10000,
  );

  it("lists the primary repository once, first, without a remove action", async () => {
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.repository),
          agentResourcesByFactoryId: {
            [PRIMARY_FACTORY_ID]: [
              { id: "ctx-primary", kind: "KIND_CONTEXT_REPO", enabled: true, repository: "ACME/api" },
              { id: "ctx-web", kind: "KIND_CONTEXT_REPO", enabled: true, repository: "acme/web" },
            ],
          },
        }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    const list = await screen.findByTestId("agent-cross-repo-list", {}, { timeout: 8000 });
    const rows = await within(list).findAllByRole("listitem", {}, { timeout: 8000 });
    expect(rows.map((row) => row.textContent)).toEqual([
      expect.stringContaining("acme/api"),
      expect.stringContaining("acme/web"),
    ]);
    const primary = rows[0]!;
    expect(within(primary).queryByRole("button", { name: AGENT_RESOURCES_COPY.removeRepository })).toBeNull();
  }, 15000);

  it("keeps existing tasks when the primary branch changes", async () => {
    const user = userEvent.setup();
    const updates = captureRepositoryUpdates();
    try {
      render(primaryRepositoryHarness());
      await user.click(await screen.findByTestId("agent-cross-repo-primary-toggle", {}, { timeout: 8000 }));
      await user.click(await screen.findByTestId("agent-primary-branch", {}, { timeout: 8000 }));
      await user.click(await screen.findByRole("option", { name: "develop" }, { timeout: 8000 }));
      await user.click(screen.getByTestId("agent-primary-save"));
      await user.click(await screen.findByTestId("agent-primary-keep-tasks", {}, { timeout: 8000 }));

      await waitFor(() => expect(updates.bodies.at(-1)?.retargetTasks).toBe(false), { timeout: 8000 });
      expect(updates.bodies.at(-1)).toMatchObject({ repository: "acme/api", defaultBranch: "develop" });
      expect(screen.getByTestId("agent-cross-repo-primary")).toHaveTextContent("develop");
    } finally {
      updates.restore();
    }
  }, 15000);

  it("can move the primary repository and update unfinished tasks", async () => {
    const user = userEvent.setup();
    const updates = captureRepositoryUpdates();
    try {
      render(primaryRepositoryHarness());
      await user.click(await screen.findByTestId("agent-cross-repo-primary-toggle", {}, { timeout: 8000 }));
      await user.click(await screen.findByTestId("agent-primary-change-repository", {}, { timeout: 8000 }));
      const picker = await screen.findByTestId("agent-primary-repository-picker", {}, { timeout: 8000 });
      await user.click(await within(picker).findByRole("option", { name: /^acme\/web$/ }, { timeout: 8000 }));
      await waitFor(() => expect(screen.getByTestId("agent-primary-save")).toBeEnabled(), { timeout: 8000 });
      await user.click(screen.getByTestId("agent-primary-save"));
      await user.click(await screen.findByTestId("agent-primary-update-tasks", {}, { timeout: 8000 }));

      await waitFor(() => expect(updates.bodies.at(-1)?.repository).toBe("acme/web"), { timeout: 8000 });
      expect(updates.bodies.at(-1)).toMatchObject({ defaultBranch: "main", retargetTasks: true });
      expect(screen.getByTestId("agent-cross-repo-primary")).toHaveTextContent("acme/web");
    } finally {
      updates.restore();
    }
  }, 15000);

  it("asks for the branch and access before it adds a repository", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.repository),
          agentResourcesByFactoryId: {},
        }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    await user.click(await screen.findByTestId("agent-cross-repo-add", {}, { timeout: 8000 }));
    const picker = await screen.findByTestId("agent-cross-repo-picker", {}, { timeout: 8000 });
    await user.click(await within(picker).findByRole("option", { name: /^acme\/web$/ }, { timeout: 8000 }));
    const settings = await within(picker).findByTestId("agent-cross-repo-settings", {}, { timeout: 8000 });
    expect(within(settings).getByTestId("agent-cross-repo-new-access")).toHaveTextContent(
      AGENT_RESOURCES_COPY.accessWrite,
    );
    await user.click(within(settings).getByTestId("agent-cross-repo-confirm"));

    const list = await screen.findByTestId("agent-cross-repo-list", {}, { timeout: 8000 });
    expect(
      await within(list).findByText(`main · ${AGENT_RESOURCES_COPY.accessWrite}`, {}, { timeout: 8000 }),
    ).toBeInTheDocument();
  }, 15000);

  it("keeps the access chosen before the repository", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.repository),
          agentResourcesByFactoryId: {},
        }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    await user.click(await screen.findByTestId("agent-cross-repo-add", {}, { timeout: 8000 }));
    const picker = await screen.findByTestId("agent-cross-repo-picker", {}, { timeout: 8000 });
    await user.click(await within(picker).findByTestId("agent-cross-repo-new-list-access", {}, { timeout: 8000 }));
    await user.click(await screen.findByRole("option", { name: AGENT_RESOURCES_COPY.accessRead }));
    await user.click(await within(picker).findByRole("option", { name: /^acme\/web$/ }, { timeout: 8000 }));
    expect(await within(picker).findByTestId("agent-cross-repo-new-access", {}, { timeout: 8000 })).toHaveTextContent(
      AGENT_RESOURCES_COPY.accessRead,
    );
    await user.click(within(picker).getByTestId("agent-cross-repo-confirm"));

    const list = await screen.findByTestId("agent-cross-repo-list", {}, { timeout: 8000 });
    expect(
      await within(list).findByText(`main · ${AGENT_RESOURCES_COPY.accessRead}`, {}, { timeout: 8000 }),
    ).toBeInTheDocument();
  }, 15000);

  it("adds a repository on a branch that the branch list does not show", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.repository),
          agentResourcesByFactoryId: {},
        }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    await user.click(await screen.findByTestId("agent-cross-repo-add", {}, { timeout: 8000 }));
    const picker = await screen.findByTestId("agent-cross-repo-picker", {}, { timeout: 8000 });
    await user.click(await within(picker).findByRole("option", { name: /^acme\/web$/ }, { timeout: 8000 }));
    await user.click(await within(picker).findByTestId("agent-cross-repo-new-branch", {}, { timeout: 8000 }));
    await user.type(await screen.findByPlaceholderText("Find a branch"), "release/v2");
    await user.click(await screen.findByRole("option", { name: 'Use "release/v2"' }));
    await user.click(within(picker).getByTestId("agent-cross-repo-confirm"));

    const list = await screen.findByTestId("agent-cross-repo-list", {}, { timeout: 8000 });
    expect(
      await within(list).findByText(`release/v2 · ${AGENT_RESOURCES_COPY.accessWrite}`, {}, { timeout: 8000 }),
    ).toBeInTheDocument();
  }, 15000);

  it("uses the default branch of a repository chosen after Back", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.repository),
          agentResourcesByFactoryId: {},
        }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    await user.click(await screen.findByTestId("agent-cross-repo-add", {}, { timeout: 8000 }));
    const picker = await screen.findByTestId("agent-cross-repo-picker", {}, { timeout: 8000 });
    await user.click(await within(picker).findByTestId("agent-cross-repo-new-list-access", {}, { timeout: 8000 }));
    await user.click(await screen.findByRole("option", { name: AGENT_RESOURCES_COPY.accessRead }));
    await user.click(await within(picker).findByRole("option", { name: /^acme\/web$/ }, { timeout: 8000 }));
    await user.click(await within(picker).findByTestId("agent-cross-repo-new-branch", {}, { timeout: 8000 }));
    await user.type(await screen.findByPlaceholderText("Find a branch"), "release/v2");
    await user.click(await screen.findByRole("option", { name: 'Use "release/v2"' }));
    await user.click(within(picker).getByRole("button", { name: AGENT_RESOURCES_COPY.back }));
    await user.click(await within(picker).findByRole("option", { name: /^acme\/mobile$/ }, { timeout: 8000 }));
    await user.click(await within(picker).findByTestId("agent-cross-repo-confirm", {}, { timeout: 8000 }));

    const list = await screen.findByTestId("agent-cross-repo-list", {}, { timeout: 8000 });
    expect(
      await within(list).findByText(`main · ${AGENT_RESOURCES_COPY.accessRead}`, {}, { timeout: 8000 }),
    ).toBeInTheDocument();
  }, 15000);

  it("treats a repository without access as read only and edits it in place", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.repository),
          agentResourcesByFactoryId: {
            [PRIMARY_FACTORY_ID]: [
              { id: "ctx-web", kind: "KIND_CONTEXT_REPO", enabled: true, repository: "acme/web", ref: "release" },
            ],
          },
        }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    const toggle = await screen.findByTestId("agent-cross-repo-toggle-ctx-web", {}, { timeout: 8000 });
    expect(toggle).toHaveTextContent(`release · ${AGENT_RESOURCES_COPY.accessRead}`);
    expect(toggle).toHaveAttribute("aria-expanded", "false");

    await user.click(toggle);

    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(await screen.findByTestId("agent-cross-repo-ctx-web-access", {}, { timeout: 8000 })).toHaveTextContent(
      AGENT_RESOURCES_COPY.accessRead,
    );
  }, 15000);

  it("lets a Bitbucket workspace give write access with multi-repo tasks", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={{
          ...factoriesFixtureWithSetupAnswers({ ...SETUP_ANSWERS.repository, vcsProvider: "bitbucket" }),
          agentResourcesByFactoryId: {},
        }}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    await user.click(await screen.findByTestId("agent-cross-repo-add", {}, { timeout: 8000 }));
    const picker = await screen.findByTestId("agent-cross-repo-picker", {}, { timeout: 8000 });
    await user.click(await within(picker).findByRole("option", { name: /^acme\/web$/ }, { timeout: 8000 }));
    const settings = await within(picker).findByTestId("agent-cross-repo-settings", {}, { timeout: 8000 });
    expect(within(settings).getByTestId("agent-cross-repo-new-access")).toHaveTextContent(
      AGENT_RESOURCES_COPY.accessWrite,
    );
    await user.click(within(settings).getByTestId("agent-cross-repo-confirm"));

    const list = await screen.findByTestId("agent-cross-repo-list", {}, { timeout: 8000 });
    expect(within(list).getByTestId("agent-cross-repo-primary")).toHaveTextContent("acme/api");
    expect(
      await within(list).findByText(`main · ${AGENT_RESOURCES_COPY.accessWrite}`, {}, { timeout: 8000 }),
    ).toBeInTheDocument();
  }, 15000);

  it("hides the workspace repository when only the letter case differs", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={factoriesFixtureWithSetupAnswers({
          ...SETUP_ANSWERS.repository,
          appRepository: "ACME/API",
        })}
        orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    await user.click(await screen.findByTestId("agent-cross-repo-add", {}, { timeout: 8000 }));
    const picker = await screen.findByTestId("agent-cross-repo-picker", {}, { timeout: 8000 });
    expect(await within(picker).findByRole("option", { name: /^acme\/web$/ }, { timeout: 8000 })).toBeInTheDocument();
    expect(within(picker).queryByRole("option", { name: /^acme\/api$/ })).not.toBeInTheDocument();
  }, 15000);

  it("asks to connect version control when nothing is connected", async () => {
    const user = userEvent.setup();
    render(
      <FactoriesHarness
        pathSuffix={agentPath}
        factoriesFixture={defaultFactoriesFixture}
        experimentalFeatures={agentPageFeatures}
      />,
    );

    await user.click(await screen.findByTestId("agent-cross-repo-add", {}, { timeout: 8000 }));
    expect(await screen.findByTestId("agent-cross-repo-picker", {}, { timeout: 8000 })).toHaveTextContent(
      AGENT_RESOURCES_COPY.crossRepoConnectGitHub,
    );
  }, 10000);
});
