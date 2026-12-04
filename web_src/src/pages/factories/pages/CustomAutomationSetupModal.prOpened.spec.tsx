import { afterEach, beforeEach, expect, it, vi } from "bun:test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { load } from "js-yaml";
import { MemoryRouter } from "react-router";
import { AutomationModalProviders } from "./AutomationModalTestProviders";
import { CustomAutomationSetupModal } from "./CustomAutomationSetupModal";
import { resetModalHooks, savedAutomation, savedYaml } from "./customAutomationModalTestSupport";

beforeEach(resetModalHooks);
afterEach(() => vi.restoreAllMocks());

function mountAutomation() {
  const onClose = vi.fn();
  const view = render(
    <MemoryRouter initialEntries={["/org/workspaces/sp?customAutomation=custom-1"]}>
      <AutomationModalProviders>
        <CustomAutomationSetupModal automationId="custom-1" columnKey="verify" yamlEnabled onClose={onClose} />
      </AutomationModalProviders>
    </MemoryRouter>,
  );
  return { ...view, onClose };
}

it.each([true, false])("saves and reopens the PR-opened draft setting %s in Verify", async (includeDrafts) => {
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
  await user.click(drafts);
  if (!includeDrafts) await user.click(drafts);
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(initial.onClose).toHaveBeenCalledTimes(1));
  expect(load(current.yaml)).toMatchObject({
    triggers: [
      { uses: "pull_request_updated" },
      { uses: "pull_request_opened", config: { include_drafts: includeDrafts } },
    ],
  });
  initial.unmount();
  mountAutomation();
  const reopened = await screen.findByRole<HTMLInputElement>("checkbox", { name: "Include draft pull requests" });
  expect(reopened.checked).toBe(includeDrafts);
  await user.click(screen.getByRole("button", { name: "Remove Every pull request commit" }));
  expect(
    screen.getByRole("button", { name: "Trigger On PR opened Starts a workspace run when a pull request opens." }),
  ).toBeInTheDocument();
});
