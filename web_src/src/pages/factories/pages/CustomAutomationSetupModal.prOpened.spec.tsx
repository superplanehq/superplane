import { afterEach, beforeEach, expect, it, vi } from "bun:test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { load } from "js-yaml";
import { MemoryRouter } from "react-router";
import { AutomationModalProviders } from "./AutomationModalTestProviders";
import { CustomAutomationSetupModal } from "./CustomAutomationSetupModal";
import { resetModalHooks, savedAutomation, savedYaml } from "./customAutomationModalTestSupport";
import type { CustomAutomationColumn } from "../lib/customAutomation";

beforeEach(resetModalHooks);
afterEach(() => vi.restoreAllMocks());

function mountAutomation(columnKey: CustomAutomationColumn) {
  const onClose = vi.fn();
  const view = render(
    <MemoryRouter initialEntries={["/org/workspaces/sp?customAutomation=custom-1"]}>
      <AutomationModalProviders>
        <CustomAutomationSetupModal automationId="custom-1" columnKey={columnKey} yamlEnabled onClose={onClose} />
      </AutomationModalProviders>
    </MemoryRouter>,
  );
  return { ...view, onClose };
}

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
