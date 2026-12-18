import { afterEach, beforeEach, expect, it, vi } from "bun:test";
import { client } from "@/api-client/client.gen";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { load } from "js-yaml";
import { MemoryRouter } from "react-router";
import type { CustomAutomationColumn } from "../lib/customAutomation";
import { AutomationModalProviders } from "./AutomationModalTestProviders";
import { CustomAutomationSetupModal } from "./CustomAutomationSetupModal";
import { hooks, resetModalHooks, savedAutomation, savedYaml } from "./customAutomationModalTestSupport";

const originalConfig = client.getConfig();
const listRepositories = vi.fn();

beforeEach(() => {
  resetModalHooks();
  listRepositories.mockReset();
  listRepositories.mockImplementation(() => Response.json({ resources: [] }));
  client.setConfig({
    baseUrl: "http://localhost",
    fetch: async (input) => {
      const url = new URL(new Request(input).url);
      if (url.pathname.endsWith("/agent-resources") && url.searchParams.get("kind") === "KIND_CONTEXT_REPO") {
        return listRepositories();
      }
      throw new Error(`Unexpected API request: ${url.pathname}`);
    },
  });
});
afterEach(() => {
  client.setConfig({ ...originalConfig, fetch: originalConfig.fetch });
  vi.restoreAllMocks();
});

function mountAutomation(columnKey: CustomAutomationColumn = "verify", vcsProvider?: string, appRepository?: string) {
  const onClose = vi.fn();
  const view = render(
    <MemoryRouter initialEntries={["/org/workspaces/sp?customAutomation=custom-1"]}>
      <AutomationModalProviders vcsProvider={vcsProvider} appRepository={appRepository}>
        <CustomAutomationSetupModal automationId="custom-1" columnKey={columnKey} yamlEnabled onClose={onClose} />
      </AutomationModalProviders>
    </MemoryRouter>,
  );
  return { ...view, onClose };
}

const membershipLabel = "Only authors with repository access";

it("saves a subset, shows an unavailable repository, and clears the selection in all mode", async () => {
  let current = {
    ...savedAutomation,
    stage: "verify",
    yaml: savedYaml.replace(
      "task_enters_stage",
      "pull_request_opened\n    config: {include_drafts: true, only_org_members: true}",
    ),
  };
  listRepositories.mockImplementationOnce(() =>
    Response.json({
      resources: [
        { repository: "acme/imports", enabled: true, access: "write" },
        { repository: "acme/docs", enabled: true, access: "read" },
        { repository: "acme/disabled", enabled: false, access: "write" },
        { repository: "acme/bitbucket", enabled: true, access: "write", vcsProvider: "bitbucket" },
      ],
    }),
  );
  vi.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
    if (init?.method === "PUT")
      current = { ...current, ...JSON.parse(String(init.body)), revision: current.revision + 1 };
    return Response.json(current);
  });
  const user = userEvent.setup();
  const initial = mountAutomation("verify", "github", "acme/app");
  await user.click(await screen.findByRole("combobox", { name: "Repositories" }));
  await user.click(screen.getByRole("option", { name: "Selected repositories" }));
  expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
  const imports = await screen.findByRole("checkbox", { name: "acme/imports" });
  expect(screen.queryByRole("checkbox", { name: /acme\/(docs|disabled|bitbucket)/ })).not.toBeInTheDocument();
  await user.click(imports);
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(initial.onClose).toHaveBeenCalledTimes(1));
  expect(load(current.yaml)).toMatchObject({
    triggers: [{ uses: "pull_request_opened", config: { repositories: ["acme/imports"] } }],
  });
  initial.unmount();

  const reopened = mountAutomation("verify", "github", "acme/app");
  expect(await screen.findByRole("checkbox", { name: "acme/imports (Unavailable)" })).toBeChecked();
  expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
  await user.click(screen.getByRole("combobox", { name: "Repositories" }));
  await user.click(screen.getByRole("option", { name: "All workspace repositories" }));
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(reopened.onClose).toHaveBeenCalledTimes(1));
  const definition = load(current.yaml) as { triggers: Array<{ config: unknown }> };
  expect(definition.triggers[0]?.config).toEqual({ include_drafts: true, only_org_members: true });
});

it("preserves saved repositories when a failed lookup succeeds on retry", async () => {
  const yaml = savedYaml.replace(
    "task_enters_stage",
    "pull_request_opened\n    config: {repositories: [acme/imports]}",
  );
  vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
    Response.json({ ...savedAutomation, stage: "verify", yaml }),
  );
  listRepositories
    .mockImplementationOnce(() => Response.json({ message: "Unavailable" }, { status: 503 }))
    .mockImplementationOnce(() =>
      Response.json({ resources: [{ repository: "acme/imports", enabled: true, access: "write" }] }),
    );
  mountAutomation("verify", "github", "acme/app");
  const retry = await screen.findByRole("button", { name: "Retry repository lookup" });
  expect(screen.getByRole("checkbox", { name: "acme/imports" })).toBeChecked();
  expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();

  await userEvent.setup().click(retry);

  await waitFor(() => expect(screen.getByRole("button", { name: "Save" })).toBeEnabled());
  expect(screen.getByRole("checkbox", { name: "acme/imports" })).toBeChecked();
});

it.each([
  ["backlog", true],
  ["custom-qa", false],
] as const)("saves and reopens PR triggers in %s", async (stage, includeDrafts) => {
  let current = {
    ...savedAutomation,
    stage,
    yaml: savedYaml,
  };
  vi.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
    if (init?.method === "PUT") current = { ...current, ...JSON.parse(String(init.body)), revision: 2 };
    return Response.json(current);
  });
  const initial = mountAutomation(stage);
  const user = userEvent.setup();
  await screen.findByLabelText("Automation name");
  await user.click(screen.getByRole("button", { name: "Add trigger" }));
  await user.click(screen.getByRole("menuitem", { name: /Every pull request commit/ }));
  await user.click(screen.getByRole("button", { name: "Add trigger" }));
  await user.click(screen.getByRole("menuitem", { name: /On PR opened/ }));
  const drafts = screen.getByRole("checkbox", { name: "Include draft pull requests" });
  expect(drafts).not.toBeChecked();
  await user.click(drafts);
  if (!includeDrafts) await user.click(drafts);
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(initial.onClose).toHaveBeenCalledTimes(1));
  expect(load(current.yaml)).toMatchObject({
    triggers: [
      { uses: "task_enters_stage" },
      { uses: "pull_request_updated" },
      { uses: "pull_request_opened", config: { include_drafts: includeDrafts } },
    ],
  });
  initial.unmount();
  mountAutomation(stage);
  const reopened = await screen.findByRole<HTMLInputElement>("checkbox", { name: "Include draft pull requests" });
  expect(reopened.checked).toBe(includeDrafts);
  expect(screen.getByRole("button", { name: "Remove Every pull request commit" })).toBeEnabled();
});

it.each([true, false])("saves and reopens both PR-opened filters in Verify (drafts: %s)", async (includeDrafts) => {
  let current = {
    ...savedAutomation,
    stage: "verify",
    yaml: savedYaml.replace("task_enters_stage", "pull_request_updated"),
  };
  vi.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
    if (init?.method === "PUT") current = { ...current, ...JSON.parse(String(init.body)), revision: 2 };
    return Response.json(current);
  });
  const initial = mountAutomation();
  const user = userEvent.setup();
  await screen.findByLabelText("Automation name");
  await user.click(screen.getByRole("button", { name: "Add trigger" }));
  await user.click(screen.getByRole("menuitem", { name: /On PR opened/ }));
  const drafts = screen.getByRole("checkbox", { name: "Include draft pull requests" });
  expect(drafts).not.toBeChecked();
  const members = screen.getByRole("checkbox", { name: membershipLabel });
  expect(members).not.toBeChecked();
  await user.click(members);
  expect(screen.queryByText(/Members: Read/)).not.toBeInTheDocument();
  await user.click(drafts);
  if (!includeDrafts) await user.click(drafts);
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(initial.onClose).toHaveBeenCalledTimes(1));
  expect(load(current.yaml)).toMatchObject({
    triggers: [
      { uses: "pull_request_updated" },
      { uses: "pull_request_opened", config: { include_drafts: includeDrafts, only_org_members: true } },
    ],
  });
  initial.unmount();
  const retuned = mountAutomation();
  const reopened = await screen.findByRole<HTMLInputElement>("checkbox", { name: "Include draft pull requests" });
  expect(reopened.checked).toBe(includeDrafts);
  const reopenedMembers = screen.getByRole("checkbox", { name: membershipLabel });
  expect(reopenedMembers).toBeChecked();
  await user.click(reopenedMembers);
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(retuned.onClose).toHaveBeenCalledTimes(1));
  expect(load(current.yaml)).toMatchObject({
    triggers: [
      { uses: "pull_request_updated" },
      { uses: "pull_request_opened", config: { include_drafts: includeDrafts, only_org_members: false } },
    ],
  });
  await user.click(screen.getByRole("button", { name: "Remove Every pull request commit" }));
  expect(
    screen.getByRole("button", { name: "Trigger On PR opened Starts a workspace run when a pull request opens." }),
  ).toBeInTheDocument();
});

it("disables repository access checks for Bitbucket without helper text", async () => {
  const yaml = savedYaml.replace("task_enters_stage", "pull_request_opened");
  vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
    Response.json({ ...savedAutomation, stage: "verify", yaml }),
  );
  mountAutomation("verify", "bitbucket");
  const checkbox = await screen.findByRole("checkbox", { name: membershipLabel });
  expect(checkbox).toBeDisabled();
  expect(checkbox).not.toHaveAccessibleDescription();
});

it("hides verification warnings when editing YAML-backed settings", async () => {
  const warning = "Skipped acme/app PR #42. GitHub denied access to repository permissions.";
  hooks.describe.mockReturnValue({
    data: { settings: { triggers: [{ startMode: "START_MODE_PR_OPENED", orgMembershipWarning: warning }] } },
  });
  const yaml = savedYaml.replace("task_enters_stage", "pull_request_opened\n    config: {only_org_members: true}");
  vi.spyOn(globalThis, "fetch").mockImplementation(async () =>
    Response.json({ ...savedAutomation, stage: "verify", yaml }),
  );
  mountAutomation("verify", "github");
  await screen.findByRole("checkbox", { name: membershipLabel });
  expect(screen.queryByText(warning)).not.toBeInTheDocument();
});
