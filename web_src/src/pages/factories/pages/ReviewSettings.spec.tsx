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

  it("edits reviewer defaults without changing commands or other inputs", async () => {
    const yaml = savedYaml.replace(
      "agent:",
      `inputs:
  review_instructions: {type: string, default: Check contracts}
  verification_instructions: {type: string, default: Verify impact}
  minimum_severity: {type: string, default: P2, enum: [P0, P1, P2, P3]}
  other: {type: string, default: keep}
agent:
  enable_reviewer: true`,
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
    fireEvent.change(await screen.findByLabelText("What should the reviewer find?"), { target: { value: policy } });
    fireEvent.change(screen.getByLabelText("How should findings be verified?"), { target: { value: "Check callers" } });
    await user.click(screen.getByRole("combobox", { name: "Minimum severity" }));
    await user.click(await screen.findByRole("option", { name: "P3" }));
    await user.click(screen.getByRole("button", { name: "Edit YAML" }));
    expect(load(screen.getByLabelText<HTMLTextAreaElement>("Automation YAML").value)).toMatchObject({
      inputs: {
        review_instructions: { default: policy },
        verification_instructions: { default: "Check callers" },
        minimum_severity: { default: "P3", enum: ["P0", "P1", "P2", "P3"] },
        other: { default: "keep" },
      },
      steps: (load(yaml) as Record<string, unknown>).steps,
    });
    await user.click(screen.getByRole("button", { name: "Open visual editor" }));
    expect(screen.getByLabelText("What should the reviewer find?")).toHaveValue(policy);
  });
});
