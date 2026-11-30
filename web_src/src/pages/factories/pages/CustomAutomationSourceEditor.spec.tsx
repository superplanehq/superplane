import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import { useCustomAutomationSourceDraft } from "@/hooks/useCustomAutomationSourceDraft";
import { CustomAutomationSourceEditor } from "./CustomAutomationSourceEditor";

vi.mock("../layout/factoriesLayoutContext", () => ({
  useFactoriesLayout: () => ({ organizationId: "org", factoryId: "factory", routeSegment: "workspace" }),
}));
vi.mock("@/hooks/useFactoryCustomAutomationData", () => ({ useFactoryCustomAutomation: () => ({}) }));
vi.mock("@/hooks/useCustomAutomationEditorAgent", () => ({ useCustomAutomationEditorAgent: () => ({ ready: false }) }));
vi.mock("@/hooks/useSelectableLLMModels", () => ({ useSelectableLLMModels: () => ({}) }));
// Keep the real trigger editor; agent controls have separate interaction coverage.
vi.mock("./PlanningReviewForm", () => ({ PlanningReviewForm: () => null }));

const source = `apiVersion: v2
kind: Automation
name: Preview
triggers: [{use: task_enters_stage}]
steps: [{name: Print, bash: echo original}]
`;
const onSave = vi.fn();
const onDelete = vi.fn();
const onClose = vi.fn();

function Editor({ saving = false, deleting = false, error = "" }) {
  const draft = useCustomAutomationSourceDraft(source, "backlog");
  return (
    <>
      <button onClick={draft.isYamlOpen ? draft.openVisualEditor : draft.openYaml}>
        {draft.isYamlOpen ? "Open visual editor" : "Edit YAML"}
      </button>
      <CustomAutomationSourceEditor
        model={draft}
        stage="backlog"
        saving={saving}
        deleting={deleting}
        error={error}
        onSave={onSave}
        onDelete={onDelete}
        onClose={onClose}
      />
    </>
  );
}

it.each(["saving", "deleting"] as const)("makes YAML read-only while %s", async (operation) => {
  const view = render(<Editor />);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Edit YAML" }));
  const yaml = screen.getByLabelText("Automation YAML");
  expect(yaml).not.toHaveAttribute("readonly");
  view.rerender(<Editor saving={operation === "saving"} deleting={operation === "deleting"} />);
  expect(yaml).toHaveAttribute("readonly");
  expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
  view.rerender(<Editor />);
  expect(yaml).not.toHaveAttribute("readonly");
  onSave.mockClear();
  onDelete.mockClear();
  onClose.mockClear();
  await user.click(screen.getByRole("button", { name: "Save" }));
  expect(onSave).toHaveBeenCalledTimes(1);
  await user.click(screen.getByRole("button", { name: "Delete" }));
  expect(onDelete).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Delete" }));
  expect(onDelete).toHaveBeenCalledTimes(1);
  await user.click(screen.getByRole("button", { name: "Cancel" }));
  expect(onClose).toHaveBeenCalledTimes(1);
});

it("clears stale triggers and local validation errors when YAML changes", async () => {
  const view = render(<Editor error="Server save error" />);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Remove When a task enters Backlog" }));
  await user.click(screen.getByRole("button", { name: "Save" }));
  await user.click(screen.getByRole("button", { name: "Edit YAML" }));
  const yamlId = screen.getByLabelText("Automation YAML").id;
  expect(screen.getByRole("alert")).toHaveTextContent("Add at least one trigger.");
  const edited = source.replace("use: task_enters_stage", "use: manual");
  fireEvent.change(screen.getByLabelText("Automation YAML"), { target: { value: edited } });
  expect(screen.getByRole("alert")).toHaveTextContent("Server save error");
  view.rerender(<Editor />);
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Open visual editor" }));
  expect(screen.getByRole("button", { name: "Remove Manual" })).toBeEnabled();
  await user.click(screen.getByRole("button", { name: "Edit YAML" }));
  expect(screen.getByLabelText("Automation YAML").id).toBe(yamlId);
  expect(screen.getByLabelText("Automation YAML")).toHaveValue(edited);
});

it("shows the external error before the draft projection problem", async () => {
  const view = render(<Editor error="Server save error" />);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Edit YAML" }));
  const invalid = source.replace("use: task_enters_stage", "use: pull_request_updated");
  fireEvent.change(screen.getByLabelText("Automation YAML"), { target: { value: invalid } });
  await user.click(screen.getByRole("button", { name: "Open visual editor" }));
  expect(screen.getByRole("alert")).toHaveTextContent("Server save error");
  view.rerender(<Editor />);
  expect(screen.getByRole("alert")).toHaveTextContent("Verify");
  fireEvent.change(screen.getByLabelText("Automation YAML"), { target: { value: source } });
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
});
