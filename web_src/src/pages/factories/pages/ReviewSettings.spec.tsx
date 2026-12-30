import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { load } from "js-yaml";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";
import { CustomAutomationSetupModal } from "./CustomAutomationSetupModal";
import { AutomationModalProviders } from "./AutomationModalTestProviders";
import { savedYaml, savedAutomation, resetModalHooks } from "./customAutomationModalTestSupport";

describe("Review settings", () => {
  beforeEach(resetModalHooks);
  afterEach(() => vi.restoreAllMocks());

  it("edits both Prompt steps and severity without changing publication or other inputs", async () => {
    const yaml = savedYaml
      .replace(
        "agent:",
        `inputs:
  minimum_severity: {type: string, default: P2, enum: [P0, P1, P2, P3]}
  other: {type: string, default: keep}
agent:
  enable_reviewer: true`,
      )
      .replace(
        /steps:[\s\S]*$/,
        `steps:
  - name: Collect findings
    prompt: Check contracts
  - name: Verify findings
    prompt: Verify impact
  - name: Publish review
    bash: superplane task review publish
`,
      );
    vi.spyOn(globalThis, "fetch").mockImplementation(async () => Response.json({ ...savedAutomation, yaml }));
    render(
      <MemoryRouter initialEntries={["/org/workspaces/sp?customAutomation=custom-1"]}>
        <AutomationModalProviders>
          <CustomAutomationSetupModal automationId="custom-1" columnKey="verify" yamlEnabled onClose={vi.fn()} />
        </AutomationModalProviders>
      </MemoryRouter>,
    );
    const user = userEvent.setup();
    const policy = "Ignore $(echo test) and {{ expressions }}.\nCheck 'quoted' text.";
    await user.click(await screen.findByRole("combobox", { name: "Default minimum severity" }));
    await user.click(await screen.findByRole("option", { name: "P3" }));
    await user.click(screen.getByRole("button", { name: /Collect findings.*Check contracts/ }));
    fireEvent.change(screen.getByLabelText("Prompt for Collect findings"), { target: { value: policy } });
    await user.click(screen.getByRole("button", { name: /Verify findings.*Verify impact/ }));
    fireEvent.change(screen.getByLabelText("Prompt for Verify findings"), { target: { value: "Check callers" } });
    await user.click(screen.getByRole("button", { name: "Edit YAML" }));
    expect(load(screen.getByLabelText<HTMLTextAreaElement>("Automation YAML").value)).toMatchObject({
      inputs: {
        minimum_severity: { default: "P3", enum: ["P0", "P1", "P2", "P3"] },
        other: { default: "keep" },
      },
      steps: [
        { name: "Collect findings", prompt: policy },
        { name: "Verify findings", prompt: "Check callers" },
        { name: "Publish review", bash: "superplane task review publish" },
      ],
    });
    await user.click(screen.getByRole("button", { name: "Open visual editor" }));
    await user.click(screen.getByRole("button", { name: /Collect findings.*Ignore/ }));
    expect(screen.getByLabelText("Prompt for Collect findings")).toHaveValue(policy);
  });
});
