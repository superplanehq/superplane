import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import type { FactoriesFactoryCustomAutomation } from "@/api-client";
import { ThemeProvider } from "@/contexts/ThemeProvider";
import { JAVASCRIPT_STEP_TEMPLATE } from "../lib/customAutomation";
import { CustomAutomationSetupForm } from "./CustomAutomationSetupForm";
import { useCustomAutomationSetupPage } from "./useCustomAutomationSetupPage";

const saveAutomation = vi.fn();
let automation: FactoriesFactoryCustomAutomation = {
  automation: { id: "automation", name: "Repository review" },
  settings: {
    startMode: "START_MODE_MANUAL",
    agent: { component: "runnerClaudeCode" },
    steps: [
      { name: "Lint", type: "TYPE_BASH", command: "make lint", secrets: ["deploy"] },
      { name: "Review", type: "TYPE_PROMPT", prompt: "Review the repository." },
    ],
  },
};

vi.mock("@/hooks/useFactoryCustomAutomationData", () => ({
  useFactoryCustomAutomation: () => ({ data: automation, isFetchedAfterMount: true }),
  useCreateFactoryCustomAutomation: () => ({ mutateAsync: saveAutomation, isPending: false }),
  useUpdateFactoryCustomAutomation: () => ({ mutateAsync: saveAutomation, isPending: false }),
}));
vi.mock("@/hooks/useOrganizationRunnerFleets", () => ({ useOrganizationRunnerFleets: () => ({}) }));
vi.mock("@/hooks/useComponentData", () => ({ useComponent: () => ({}) }));
vi.mock("@monaco-editor/react", () => ({
  Editor: ({
    value,
    onChange,
    options,
  }: {
    value: string;
    onChange: (value: string) => void;
    options: { ariaLabel: string; readOnly: boolean };
  }) => (
    <textarea
      aria-label={options.ariaLabel}
      readOnly={options.readOnly}
      value={value}
      onChange={(event) => onChange(event.target.value)}
    />
  ),
}));
vi.mock("@/hooks/useByokRunnerModelDefault", () => ({ useByokRunnerModelDefault: () => undefined }));
vi.mock("@/hooks/useExperimentalFeature", () => ({ useExperimentalFeature: () => ({ has: () => false }) }));
vi.mock("@/hooks/useFactoryAgentResources", () => ({ useFactoryAgentResources: () => ({}) }));
vi.mock("@/hooks/useIntegrations", () => ({ useConnectedIntegrations: () => ({}) }));
vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ canAct: () => false }) }));
vi.mock("@/hooks/useSecrets", () => ({
  useSecrets: () => ({
    data: [{ metadata: { name: "figma-api-key" } }, { metadata: { name: "deploy" } }],
    isLoading: false,
  }),
}));

function Editor() {
  const model = useCustomAutomationSetupPage({
    organizationId: "org",
    factoryId: "factory",
    factoryKey: "workspace",
    automationId: "automation",
  });
  return (
    <ThemeProvider>
      <CustomAutomationSetupForm
        name={model.name}
        icon={model.icon}
        triggers={model.triggers}
        draft={model.draft}
        organizationId="org"
        factoryId="factory"
        factoryKey="workspace"
        saving={model.saving}
        deleting={false}
        error={model.saveError}
        onNameChange={model.setName}
        onIconChange={model.setIcon}
        onTriggersChange={model.setTriggers}
        onDraftChange={model.setDraft}
        onSave={() => void model.save()}
        onClose={() => {}}
      />
    </ThemeProvider>
  );
}

it("searches prompt and bash secrets and preserves selections through save and reopen", async () => {
  const user = userEvent.setup();
  saveAutomation.mockResolvedValue({});
  let view = render(<Editor />);
  await user.click(screen.getByRole("button", { name: /Prompt Review/ }));
  await user.click(screen.getByRole("combobox", { name: "Add secret" }));
  expect(screen.queryByText("Create new secret")).not.toBeInTheDocument();
  await user.type(screen.getByPlaceholderText("Find a secret"), "unmatched");
  expect(screen.getByText("No matching secrets.")).toBeVisible();
  await user.clear(screen.getByPlaceholderText("Find a secret"));
  await user.type(screen.getByPlaceholderText("Find a secret"), "FIGMA");
  await user.keyboard("{ArrowDown}{Enter}");
  expect(screen.getByRole("button", { name: "Remove figma-api-key" })).toBeVisible();
  await user.click(screen.getByRole("combobox", { name: "Type" }));
  await user.click(screen.getByRole("option", { name: "Bash" }));
  await user.click(screen.getByRole("combobox", { name: "Add secret" }));
  expect(screen.getByPlaceholderText("Find a secret")).toHaveValue("");
  expect(screen.queryByRole("option", { name: "figma-api-key" })).not.toBeInTheDocument();
  await user.type(screen.getByPlaceholderText("Find a secret"), "DEPLOY");
  await user.click(screen.getByRole("option", { name: "deploy" }));
  await user.click(screen.getByRole("combobox", { name: "Type" }));
  await user.click(screen.getByRole("option", { name: "Prompt" }));
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(saveAutomation).toHaveBeenCalled());
  const saved = saveAutomation.mock.calls.at(-1)![0];
  expect(saved.settings.steps[1].secrets).toEqual(["figma-api-key", "deploy"]);
  view.unmount();
  automation = { automation: automation.automation, settings: saved.settings };
  view = render(<Editor />);
  await user.click(screen.getByRole("button", { name: /Prompt Review/ }));
  await user.click(screen.getByRole("button", { name: "Remove figma-api-key" }));
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(saveAutomation).toHaveBeenCalledTimes(2));
  expect(saveAutomation.mock.calls.at(-1)![0].settings.steps[1].secrets).toEqual(["deploy"]);
  view.unmount();
});

it("creates a JavaScript step, saves its script and secrets, and reopens it", async () => {
  const previous = automation;
  automation = {
    ...automation,
    settings: {
      ...automation.settings,
      steps: [{ name: "Report", type: "TYPE_BASH", command: "", secrets: ["deploy"] }],
    },
  };
  const user = userEvent.setup();
  let view = render(<Editor />);
  try {
    await user.click(screen.getByText("Report"));
    await user.click(screen.getByRole("combobox", { name: "Type" }));
    await user.click(screen.getByRole("option", { name: "JavaScript" }));
    const editor = screen.getByRole("textbox", { name: "JavaScript for Report" });
    expect(editor).toHaveValue(JAVASCRIPT_STEP_TEMPLATE);
    const script =
      'import { SuperPlane } from "@superplane/sdk";\nawait new SuperPlane().artifacts.add({type: "markdown", body: "Done"});';
    fireEvent.change(editor, { target: { value: script } });
    saveAutomation.mockClear();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(saveAutomation).toHaveBeenCalledTimes(1));
    const saved = saveAutomation.mock.calls[0]![0];
    expect(saved.settings.steps).toEqual([
      { name: "Report", type: "TYPE_JAVASCRIPT", command: script, secrets: ["deploy"] },
    ]);
    automation = { ...automation, settings: saved.settings };
    view.unmount();
    view = render(<Editor />);
    await user.click(screen.getByText("Report"));
    expect(screen.getByRole("textbox", { name: "JavaScript for Report" })).toHaveValue(script);
  } finally {
    view.unmount();
    automation = previous;
  }
});
