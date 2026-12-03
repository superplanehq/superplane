import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";
import { CustomAutomationSetupModal } from "./CustomAutomationSetupModal";
import { AutomationModalProviders } from "./AutomationModalTestProviders";
import { hooks, savedAutomation, resetModalHooks } from "./customAutomationModalTestSupport";

describe("GitHub-managed custom automation configuration", () => {
  beforeEach(resetModalHooks);
  afterEach(() => vi.restoreAllMocks());

  it.each([false, true])(
    "keeps the editor available for inspection with YAML editor enabled: %s",
    async (yamlEnabled) => {
      const fetch = vi.spyOn(globalThis, "fetch").mockResolvedValue(Response.json(savedAutomation));
      const onClose = vi.fn();
      render(
        <MemoryRouter initialEntries={["/org/workspaces/sp?customAutomation=custom-1"]}>
          <AutomationModalProviders yamlManaged>
            <CustomAutomationSetupModal
              automationId="custom-1"
              columnKey="backlog"
              yamlEnabled={yamlEnabled}
              onClose={onClose}
            />
          </AutomationModalProviders>
        </MemoryRouter>,
      );
      const user = userEvent.setup();
      const name = await screen.findByLabelText("Automation name");
      expect(name).toHaveValue(yamlEnabled ? "Preview" : "Deploy preview");
      expect(name).toBeDisabled();
      expect(screen.getByRole("tab", { name: "Configuration" })).toBeVisible();
      expect(screen.queryByRole("note")).not.toBeInTheDocument();
      expect(screen.queryByRole("tooltip")).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Add trigger" })).toBeDisabled();
      expect(screen.getByRole("button", { name: "Add step" })).toBeDisabled();
      expect(screen.getByRole("button", { name: "Delete" })).toBeDisabled();
      expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
      if (yamlEnabled) expect(screen.getByRole("button", { name: "Edit YAML" })).toBeDisabled();

      await user.hover(name);
      expect(await screen.findByRole("tooltip")).toHaveTextContent(
        "YAML manages these settings. Edit the YAML file in GitHub to change them.",
      );
      await user.hover(screen.getByRole("tab", { name: "Configuration" }));

      await user.click(
        screen.getByRole("button", { name: yamlEnabled ? /Review.*Review the preview/ : /Deploy.*Deploy the preview/ }),
      );
      expect(screen.getByLabelText("Name")).toBeDisabled();
      expect(screen.getByLabelText(yamlEnabled ? "Prompt for Review" : "Prompt for Deploy")).toHaveAttribute(
        "readonly",
      );
      expect(screen.getByRole("combobox", { name: "Add secret" })).toBeDisabled();
      await user.click(screen.getByRole("tab", { name: "Runs" }));
      expect(screen.getByText("SP-123")).toBeVisible();
      await user.click(screen.getByRole("tab", { name: "Configuration" }));
      await user.click(screen.getByRole("button", { name: "Save" }));
      await user.click(screen.getByRole("button", { name: "Delete" }));
      expect(hooks.update).not.toHaveBeenCalled();
      expect(hooks.delete).not.toHaveBeenCalled();
      expect(fetch.mock.calls.every(([, init]) => !init?.method || init.method === "GET")).toBe(true);
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      expect(onClose).toHaveBeenCalledTimes(1);
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    },
  );
});
