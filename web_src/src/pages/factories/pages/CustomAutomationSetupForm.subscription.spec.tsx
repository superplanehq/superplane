import type { FactoriesFactory, FactoriesFactoryCustomAutomation } from "@/api-client";
import type { useSelectableLLMModels } from "@/hooks/useSelectableLLMModels";
import { selectableLLMModelsFromResponse } from "@/lib/selectableLLMModels";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "bun:test";
import { MemoryRouter } from "react-router";

import { AutomationModalProviders } from "./AutomationModalTestProviders";
import { CursorSubscriptionAccessContext } from "../subscriptions/subscriptionActionContext";
import { SourceEditor } from "./customAutomationEditorTestSupport";
import { CustomAutomationSetupForm } from "./CustomAutomationSetupForm";
import { useCustomAutomationSetupPage } from "./useCustomAutomationSetupPage";

let automation: FactoriesFactoryCustomAutomation | undefined;
let automationQueryStatus = { isFetchedAfterMount: true, isError: false };
type SaveInput = { name: string; settings: FactoriesFactoryCustomAutomation["settings"] };
const saveAutomation = async (input: SaveInput) => {
  automation = { automation: { id: "automation", name: input.name }, settings: input.settings };
  return automation;
};
const createAutomation = vi.fn(saveAutomation);
const updateAutomation = vi.fn(saveAutomation);

vi.mock("@/hooks/useFactoryCustomAutomationData", () => ({
  useFactoryCustomAutomation: (_org: string, _factory: string, id?: string) => ({
    data: id ? automation : undefined,
    ...automationQueryStatus,
  }),
  useCreateFactoryCustomAutomation: () => ({ mutateAsync: createAutomation, isPending: false }),
  useUpdateFactoryCustomAutomation: () => ({ mutateAsync: updateAutomation, isPending: false }),
}));
let ownerSettings: FactoriesFactory["onboarding"];
vi.mock("@/hooks/useFactoryOwnerEligibility", () => ({
  useFactoryOwnerEligibility: () => ({
    isSuccess: true,
    data: {
      members: [
        { userId: "former", eligible: false },
        { userId: "current", eligible: true },
      ],
    },
  }),
}));
vi.mock("../layout/factoriesLayoutContext", () => ({
  useOptionalFactoriesLayout: () => ({
    organizationId: "org",
    factoryId: "factory",
    factoryKey: "workspace",
    factory: { onboarding: ownerSettings },
  }),
}));
vi.mock("@/hooks/useOrganizationRunnerFleets", () => ({ useOrganizationRunnerFleets: () => ({}) }));
vi.mock("@/hooks/useComponentData", () => ({
  useComponent: (_org: string, component: string) => ({
    data: {
      configuration: [
        {
          name: "model",
          type: "hosted-model",
          typeOptions: { hostedModel: { provider: component === "runnerSuperPlane" ? "all" : "openai" } },
        },
      ],
    },
  }),
}));
vi.mock("@/hooks/useSelectableLLMModels", () => ({
  useSelectableLLMModels: (_org: string, options?: Parameters<typeof useSelectableLLMModels>[1]) => ({
    data:
      options?.factoryId === "factory"
        ? selectableLLMModelsFromResponse(
            [
              {
                source: { id: "subscription" },
                provider: { id: "cursor" },
                model: { id: "composer::native", name: "Composer" },
                key: "subscription::cursor::composer::native",
                cursorVariants: [{ id: "effort-high", name: "High effort" }],
              },
              ...["auto-smart", "default"].map((id) => ({
                source: { id: "subscription" },
                provider: { id: "cursor" },
                model: { id, name: "Auto" },
                key: `subscription::cursor::${id}`,
                label: "Auto",
                cursorVariants: id === "auto-smart" ? [{ id: "effort-high", name: "High effort" }] : [],
              })),
              {
                source: { id: "subscription" },
                provider: { id: "openai" },
                model: { id: "gpt-5.4" },
                key: "subscription::openai::gpt-5.4",
              },
              {
                source: { id: "subscription" },
                provider: { id: "openai" },
                model: { id: "gpt-5.3" },
                key: "subscription::openai::gpt-5.3",
              },
              {
                source: { id: "byok" },
                provider: { id: "openai" },
                model: { id: "gpt-4o" },
                key: "byok::openai::gpt-4o",
              },
            ],
            options.sources,
          )
        : [],
    isLoading: false,
    isError: false,
  }),
}));
vi.mock("@/hooks/useOrganizationWorkspaceUsage", () => ({ useOrganizationWorkspaceUsage: () => ({}) }));
vi.mock("@/hooks/useIntegrations", () => ({ useConnectedIntegrations: () => ({}) }));
vi.mock("@/hooks/useCanvasData", () => ({ useCanvas: () => ({ data: undefined, isPending: false }) }));
vi.mock("@/hooks/useExperimentalFeature", () => ({ useExperimentalFeature: () => ({ has: () => false }) }));
vi.mock("@/hooks/useFactoryAgentResources", () => ({ useFactoryAgentResources: () => ({}) }));
vi.mock("@/hooks/useSecrets", () => ({ useSecrets: () => ({ data: [] }) }));
vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ canAct: () => false }) }));
vi.mock("@/contexts/useTheme", () => ({ useTheme: () => ({ resolvedTheme: "light" }) }));
vi.mock("@monaco-editor/react", () => ({
  Editor: ({ value, onChange }: { value: string; onChange: (value: string) => void }) => (
    <textarea aria-label="Commands" value={value} onChange={(event) => onChange(event.target.value)} />
  ),
}));

beforeEach(() => {
  automation = undefined;
  automationQueryStatus = { isFetchedAfterMount: true, isError: false };
  ownerSettings = { codexDefaultOwnerId: "former" };
  createAutomation.mockClear();
  updateAutomation.mockClear();
});

function Editor({ factory, editing = false }: { factory?: FactoriesFactory; editing?: boolean }) {
  const model = useCustomAutomationSetupPage({
    organizationId: "org",
    factoryId: "factory",
    factoryKey: "workspace",
    factory,
    automationId: editing ? "automation" : undefined,
  });
  return (
    <MemoryRouter>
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
    </MemoryRouter>
  );
}

const subscriptionFactory: FactoriesFactory = {
  onboarding: { agentHarness: "AGENT_HARNESS_SUPERPLANE", codexSubscription: true },
};

it("explains why an unattended Grok Build trigger cannot use an ineligible workspace owner", async () => {
  const user = userEvent.setup();
  const factory = { onboarding: { ...subscriptionFactory.onboarding, subscriptionProvider: "cursor" } };
  render(
    <CursorSubscriptionAccessContext.Provider value={{ enabled: true }}>
      <Editor factory={factory} />
    </CursorSubscriptionAccessContext.Provider>,
  );
  expect(screen.queryByText(/default owner/i)).toBeNull();
  await user.click(screen.getByRole("button", { name: "Add trigger" }));
  await user.click(screen.getByRole("menuitem", { name: /Schedule/ }));
  expect(screen.getByText(/default owner.*Grok Build/i)).toBeVisible();
});

it.each([
  { defaultOwner: undefined, eligible: true },
  { defaultOwner: "current", eligible: true },
  { defaultOwner: "current", eligible: false },
])(
  "checks unattended Grok Build runs with default owner $defaultOwner and eligible rotation $eligible",
  async ({ defaultOwner, eligible }) => {
    const user = userEvent.setup();
    ownerSettings = {
      ...subscriptionFactory.onboarding,
      subscriptionProvider: "cursor",
      codexAssignmentMode: "round_robin",
      codexAssignmentMemberIds: [eligible ? "current" : "former"],
      codexDefaultOwnerId: defaultOwner,
    };
    render(
      <CursorSubscriptionAccessContext.Provider value={{ enabled: true }}>
        <Editor factory={{ onboarding: ownerSettings }} />
      </CursorSubscriptionAccessContext.Provider>,
    );
    await user.click(screen.getByRole("button", { name: "Add trigger" }));
    await user.click(screen.getByRole("menuitem", { name: /Schedule/ }));
    if (!defaultOwner) expect(screen.getByText(/default owner.*Grok Build/i)).toBeVisible();
    else if (eligible) expect(screen.queryByText(/Runs without a task are disabled/i)).not.toBeInTheDocument();
    else expect(screen.getByText(/Round robin.*Grok Build/i)).toBeVisible();
  },
);

it.each([
  { label: "Composer", model: "composer::native", variant: "effort-high" },
  { label: "Auto", model: "auto-smart", variant: undefined },
])("saves and reopens a native Grok Build model and selects $label", async ({ label, model, variant }) => {
  const user = userEvent.setup();
  const factory = { onboarding: { ...subscriptionFactory.onboarding, subscriptionProvider: "cursor" } };
  const view = render(
    <CursorSubscriptionAccessContext.Provider value={{ enabled: true }}>
      <Editor factory={factory} />
    </CursorSubscriptionAccessContext.Provider>,
  );
  await user.click(screen.getByTestId("field-model-hosted-model"));
  expect(screen.queryByRole("menuitem", { name: "gpt-5.4" })).not.toBeInTheDocument();
  await user.click(screen.getByRole("menuitem", { name: "Composer" }));
  await user.click(screen.getByTestId("field-model-hosted-model"));
  expect(screen.queryByRole("menuitem", { name: /^Variant/ })).not.toBeInTheDocument();
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: "Add step" }));
  fireEvent.change(screen.getByRole("textbox", { name: "Commands" }), { target: { value: "make lint" } });
  await user.click(screen.getByRole("button", { name: /Trigger Manual/ }));
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(createAutomation).toHaveBeenCalledTimes(1));
  expect(automation?.settings?.agent).toEqual({
    component: "runnerCursor",
    model: "composer::native",
    credentialSource: "subscription",
  });
  view.unmount();
  automation!.settings!.agent!.cursorVariant = "effort-high";
  render(
    <CursorSubscriptionAccessContext.Provider value={{ enabled: true }}>
      <Editor factory={factory} editing />
    </CursorSubscriptionAccessContext.Provider>,
  );
  expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("Composer");
  await user.click(screen.getByTestId("field-model-hosted-model"));
  await user.click(screen.getByRole("menuitem", { name: label }));
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(updateAutomation).toHaveBeenCalledTimes(1));
  expect(automation?.settings?.agent?.model).toBe(model);
  expect(automation?.settings?.agent?.cursorVariant).toBe(variant);
});

it("saves a GitHub trigger that is only available in YAML", async () => {
  const source = [
    "apiVersion: v2",
    "kind: Automation",
    "name: Review",
    "triggers: [{uses: github_pull_request, config: {repository: acme/app}}]",
    "steps: [{name: Review, prompt: Review the changes.}]",
  ].join("\n");
  const save = vi.fn();
  render(
    <AutomationModalProviders>
      <SourceEditor source={source} save={save} stage="verify" />
    </AutomationModalProviders>,
  );
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(save).toHaveBeenCalledWith(
    expect.objectContaining({ triggers: [{ uses: "github_pull_request", config: { repository: "acme/app" } }] }),
  );
});

it("shows the source editor model picker only after a successful fetch after mount", () => {
  automation = { settings: { agent: { component: "runnerCodex", credentialSource: "subscription" } } };
  const source = [
    "apiVersion: v2",
    "kind: Automation",
    "name: Review",
    "triggers: [{uses: manual}]",
    "steps: [{name: Review, prompt: Review the changes.}]",
  ].join("\n");
  const editor = () => (
    <AutomationModalProviders>
      <SourceEditor source={source} save={vi.fn()} automationId="saved" />
    </AutomationModalProviders>
  );

  automationQueryStatus = { isFetchedAfterMount: false, isError: false };
  const view = render(editor());
  expect(screen.queryByTestId("field-model-hosted-model")).not.toBeInTheDocument();

  automationQueryStatus = { isFetchedAfterMount: true, isError: true };
  view.rerender(editor());
  expect(screen.queryByTestId("field-model-hosted-model")).not.toBeInTheDocument();

  automationQueryStatus = { isFetchedAfterMount: true, isError: false };
  view.rerender(editor());
  expect(screen.getByTestId("field-model-hosted-model")).toBeVisible();
});

it("saves command-only YAML with a thinking level in a Grok Build workspace", async () => {
  automation = { settings: { agent: { component: "runnerCursor", credentialSource: "subscription" } } };
  const source = [
    "apiVersion: v2",
    "kind: Automation",
    "name: Check",
    "agent: {thinking_level: high}",
    "triggers: [{uses: manual}]",
    "steps: [{name: Check, bash: make lint}]",
  ].join("\n");
  const save = vi.fn();
  render(
    <AutomationModalProviders>
      <CursorSubscriptionAccessContext.Provider value={{ enabled: true }}>
        <SourceEditor source={source} save={save} automationId="saved" />
      </CursorSubscriptionAccessContext.Provider>
    </AutomationModalProviders>,
  );
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(save).toHaveBeenCalled();
});

for (const delayedSubscription of [false, true]) {
  it(`creates and reopens a subscription automation (${delayedSubscription ? "updated" : "initial"} onboarding)`, async () => {
    const user = userEvent.setup();
    const view = render(
      <Editor
        factory={
          delayedSubscription
            ? { onboarding: { ...subscriptionFactory.onboarding, codexSubscription: false } }
            : subscriptionFactory
        }
      />,
    );
    if (delayedSubscription) {
      view.rerender(<Editor factory={subscriptionFactory} />);
    }
    expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("Default");
    await user.click(screen.getByRole("button", { name: "Add step" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Commands" }), { target: { value: "make lint" } });
    await user.click(screen.getByRole("button", { name: /Trigger Manual/ }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(createAutomation).toHaveBeenCalledTimes(1));
    expect(createAutomation.mock.calls[0]![0].settings?.agent).toEqual({
      component: "runnerCodex",
      model: "",
      credentialSource: "subscription",
    });

    await user.click(screen.getByTestId("field-model-hosted-model"));
    expect(screen.getByRole("menuitem", { name: "gpt-5.4" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: /gpt-4o/ })).not.toBeInTheDocument();
    await user.click(screen.getByRole("menuitem", { name: "gpt-5.3" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(createAutomation).toHaveBeenCalledTimes(2));
    expect(createAutomation.mock.calls[1]![0].settings?.agent).toEqual({
      component: "runnerCodex",
      model: "gpt-5.3",
      credentialSource: "subscription",
    });
    view.unmount();
    render(<Editor factory={subscriptionFactory} editing />);
    expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("gpt-5.3");
    expect(updateAutomation).not.toHaveBeenCalled();
  });
}

it("changes a saved subscription model without applying workspace agent defaults", async () => {
  automation = {
    automation: { id: "automation", name: "Review" },
    settings: {
      agent: { component: "runnerCodex", model: "gpt-5.3", credentialSource: "subscription" },
      steps: [{ name: "Review", type: "TYPE_PROMPT", prompt: "Review the change." }],
    },
  };
  const user = userEvent.setup();
  const view = render(<Editor factory={subscriptionFactory} editing />);
  view.rerender(
    <Editor factory={{ onboarding: { agentHarness: "AGENT_HARNESS_SUPERPLANE", codexSubscription: false } }} editing />,
  );
  expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("gpt-5.3");
  await user.click(screen.getByTestId("field-model-hosted-model"));
  expect(screen.queryByRole("menuitem", { name: /gpt-4o/ })).not.toBeInTheDocument();
  await user.click(screen.getByRole("menuitem", { name: "gpt-5.4" }));
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(updateAutomation).toHaveBeenCalledTimes(1));
  expect(updateAutomation.mock.calls[0]![0].settings?.agent).toEqual({
    component: "runnerCodex",
    model: "gpt-5.4",
    credentialSource: "subscription",
  });
  view.unmount();
  render(<Editor factory={subscriptionFactory} editing />);
  expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("gpt-5.4");
  expect(createAutomation).not.toHaveBeenCalled();
});

it.each([
  { agent: "{harness: cursor, model: 'openai::native'}", yaml: false, component: "runnerCodex" },
  { agent: "{harness: cursor, model: 'openai::native'}", yaml: true, component: "runnerCodex" },
  { agent: "{model: 'openai::native', cursor_variant: effort=high}", yaml: false, component: "runnerCodex" },
  { agent: "{thinking_level: high}", yaml: true, component: "runnerCursor" },
])("blocks unsupported settings for $component: $agent, YAML $yaml", async ({ agent, yaml, component }) => {
  automation = { settings: { agent: { component, credentialSource: "subscription" } } };
  const source = [
    "apiVersion: v2",
    "kind: Automation",
    "name: Review",
    `agent: ${agent}`,
    "triggers: [{uses: manual}]",
    "steps: [{name: Review, prompt: Review the changes.}]",
  ].join("\n");
  const save = vi.fn();
  const user = userEvent.setup();
  render(
    <AutomationModalProviders>
      <CursorSubscriptionAccessContext.Provider value={{ enabled: true }}>
        <SourceEditor
          source={yaml ? source.replace(`agent: ${agent}\n`, "") : source}
          save={save}
          automationId="saved"
        />
      </CursorSubscriptionAccessContext.Provider>
    </AutomationModalProviders>,
  );
  if (yaml) {
    await user.click(screen.getByRole("button", { name: "Edit YAML" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Automation YAML" }), { target: { value: source } });
  }
  await user.click(screen.getByRole("button", { name: "Save" }));
  expect(save).not.toHaveBeenCalled();
  expect(screen.getByRole("alert")).toBeVisible();
  if (component === "runnerCursor")
    expect(screen.getByRole("alert")).toHaveTextContent(/does not support a thinking level/i);
  if (!yaml) await user.click(screen.getByRole("button", { name: "Edit YAML" }));
  expect(screen.getByRole("textbox", { name: "Automation YAML" })).toHaveValue(source);
});

it("saves a Claude harness that inherits subscription credentials", async () => {
  automation = { settings: { agent: { component: "runnerClaudeCode", credentialSource: "subscription" } } };
  const source = [
    "apiVersion: v2",
    "kind: Automation",
    "name: Review",
    "agent: {harness: claude-code}",
    "triggers: [{uses: manual}]",
    "steps: [{name: Review, prompt: Review the changes.}]",
  ].join("\n");
  const save = vi.fn();
  render(
    <AutomationModalProviders>
      <SourceEditor source={source} save={save} automationId="saved" />
    </AutomationModalProviders>,
  );
  await userEvent.setup().click(screen.getByRole("button", { name: "Save" }));
  expect(save).toHaveBeenCalledOnce();
});
