import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";
import { automationDefinitionYaml } from "../lib/customAutomationDefinition";
import { CustomAutomationSetupModal } from "./CustomAutomationSetupModal";
import { AutomationModalProviders } from "./AutomationModalTestProviders";
import { hooks, savedAutomation, savedYaml, resetModalHooks, sourceSync } from "./customAutomationModalTestSupport";

vi.mock("@/hooks/useFactoryWebhooks", () => ({
  useFactoryWebhooks: () => ({ data: [{ id: "hook-1", name: "Deploy hook", url: "https://example.com/hook" }] }),
}));

describe("GitHub-managed custom automation configuration", () => {
  beforeEach(resetModalHooks);
  afterEach(() => vi.restoreAllMocks());

  it("expands saved schedules and webhooks while keeping their settings disabled", async () => {
    const saved = {
      ...sourceSync.updated,
      yaml: automationDefinitionYaml({
        ...sourceSync.next,
        triggers: [...sourceSync.next.triggers, { id: "hook", uses: "webhook", config: { webhook_id: "hook-1" } }],
      }),
    };
    vi.spyOn(globalThis, "fetch").mockResolvedValue(Response.json(saved));
    render(
      <MemoryRouter initialEntries={["/org/workspaces/sp?customAutomation=custom-1"]}>
        <AutomationModalProviders yamlManaged>
          <CustomAutomationSetupModal automationId="custom-1" columnKey="backlog" yamlEnabled onClose={vi.fn()} />
        </AutomationModalProviders>
      </MemoryRouter>,
    );
    const user = userEvent.setup();
    const schedule = await screen.findByRole("button", { name: /^Schedule/ });
    expect(schedule).toBeEnabled();
    await user.click(schedule);
    expect(screen.getByLabelText("Cron expression")).toHaveValue("30 11 * * *");
    expect(screen.getByLabelText("Cron expression")).toBeDisabled();
    expect(screen.getByRole("combobox", { name: "Timezone" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: /^Webhook/ }));
    expect(await screen.findByText("https://example.com/hook")).toBeVisible();
    expect(screen.getByRole("combobox", { name: "Webhook" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Remove Webhook" })).toBeDisabled();
    expect(hooks.update).not.toHaveBeenCalled();
  });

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
      if (yamlEnabled) {
        expect(screen.queryAllByRole("button", { name: "Edit YAML" }).length).toBe(0);
        expect(screen.getByRole("button", { name: "View YAML" })).toBeEnabled();
      }

      await user.hover(name);
      expect(await screen.findByRole("tooltip")).toHaveTextContent(
        "YAML manages these settings. Edit the YAML file in the source repository to change them.",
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
      if (yamlEnabled) {
        await user.click(screen.getByRole("button", { name: "View YAML" }));
        const yaml = screen.getByRole("textbox", { name: "Automation YAML" });
        expect(yaml).toHaveValue(savedYaml);
        expect(yaml).toBeEnabled();
        expect(yaml).toHaveAttribute("readonly");
        await user.click(yaml);
        expect(yaml).toHaveFocus();
        await user.type(yaml, "# Cannot edit");
        expect(yaml).toHaveValue(savedYaml);
        fireEvent.change(yaml, { target: { value: `${savedYaml}# Cannot edit\n` } });
        expect(yaml).toHaveValue(savedYaml);
        expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
        expect(screen.getByRole("button", { name: "Delete" })).toBeDisabled();
      }
      await user.click(screen.getByRole("tab", { name: "Runs" }));
      expect(screen.getByText("SP-123")).toBeVisible();
      expect(screen.queryByRole("button", { name: "Open visual editor" })).not.toBeInTheDocument();
      await user.click(screen.getByRole("tab", { name: "Configuration" }));
      if (yamlEnabled) {
        expect(screen.getByRole("textbox", { name: "Automation YAML" })).toHaveValue(savedYaml);
        expect(screen.getByRole("button", { name: "Open visual editor" })).toBeEnabled();
        await user.click(screen.getByRole("button", { name: "Open visual editor" }));
        expect(screen.getByLabelText("Automation name")).toBeDisabled();
        expect(screen.getByRole("button", { name: "Add step" })).toBeDisabled();
        expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
        expect(screen.getByRole("button", { name: "Delete" })).toBeDisabled();
      }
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
