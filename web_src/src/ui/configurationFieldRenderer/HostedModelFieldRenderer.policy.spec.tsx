import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeAll, describe, expect, it, vi } from "bun:test";
import type { ConfigurationField } from "@/api-client";
import { useSelectableLLMModels } from "@/hooks/useSelectableLLMModels";
import type { SelectableLLMModel, SelectableLLMSourceID } from "@/lib/selectableLLMModels";
import { HostedModelFieldRenderer } from "./HostedModelFieldRenderer";

vi.mock("@/hooks/useSelectableLLMModels", () => ({ useSelectableLLMModels: vi.fn() }));
vi.mock("@/hooks/useOrganizationWorkspaceUsage", () => ({
  useOrganizationWorkspaceUsage: () => ({
    data: { defaultHostedProvider: "openai", defaultHostedModel: "permitted" },
    isLoading: false,
  }),
}));
vi.mock("@/hooks/useCanvasData", () => ({ useCanvas: () => ({ data: undefined, isPending: false }) }));

beforeAll(() => {
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.setPointerCapture ??= () => {};
  Element.prototype.releasePointerCapture ??= () => {};
  Element.prototype.scrollIntoView ??= () => {};
});

function createField(provider = "anthropic"): ConfigurationField {
  return {
    name: "model",
    label: "Model",
    type: "hosted-model",
    placeholder: "Select a model",
    typeOptions: { hostedModel: { provider } },
  };
}

function createSuperPlaneField() {
  return createField("all");
}

function selectableModel(source: SelectableLLMSourceID, provider: string, id: string, name = id): SelectableLLMModel {
  return {
    source: { id: source, name: source },
    provider: { id: provider, name: provider },
    model: { id, name },
    key: `${source}::${provider}::${id}`,
    label: source === "subscription" ? name : `${provider}/${id}`,
  };
}

function mockSelectableModels(models: SelectableLLMModel[], defaultThinkingLevels?: string[]) {
  vi.mocked(useSelectableLLMModels).mockImplementation(
    (_organizationId, options) =>
      ({
        data: models.filter((model) => options?.sources?.includes(model.source.id as SelectableLLMSourceID)),
        defaultThinkingLevels,
        isLoading: false,
        isError: false,
      }) as unknown as ReturnType<typeof useSelectableLLMModels>,
  );
}

function renderField(element: React.ReactElement) {
  return render(<MemoryRouter>{element}</MemoryRouter>);
}

describe("empty model catalog with a saved model", () => {
  it("disables the model and thinking picker", () => {
    mockSelectableModels([]);

    renderField(
      <HostedModelFieldRenderer
        field={createField()}
        value="claude-sonnet-4-6"
        onChange={vi.fn()}
        organizationId="org-1"
      />,
    );

    expect(screen.getByTestId("field-model-hosted-model")).toBeDisabled();
  });

  it("lets users clear the saved model without changing thinking in model-only mode", async () => {
    const user = userEvent.setup();
    const onValuesChange = vi.fn();
    mockSelectableModels([]);

    renderField(
      <HostedModelFieldRenderer
        field={createField()}
        value="claude-sonnet-4-6"
        onChange={vi.fn()}
        onValuesChange={onValuesChange}
        allValues={{ thinkingLevel: "high" }}
        organizationId="org-1"
        modelOnly
      />,
    );

    await user.click(screen.getByTestId("field-model-hosted-model"));
    await user.click(screen.getByRole("menuitem", { name: "Use default model" }));
    expect(onValuesChange).toHaveBeenCalledWith({ model: undefined, thinkingLevel: "high" });
  });
});

describe("subscription model picker", () => {
  it("shows Default for an unset model and saves an explicit subscription selection", async () => {
    mockSelectableModels([
      selectableModel("subscription", "openai", "gpt-5.4"),
      selectableModel("subscription", "openai", "gpt-6.2-sol"),
      selectableModel("subscription", "openai", "gpt-6.2-astra"),
      selectableModel("byok", "openai", "gpt-4o"),
    ]);
    const onChange = vi.fn();
    const field = createField("openai");
    const picker = (value: string) => (
      <MemoryRouter>
        <HostedModelFieldRenderer
          field={field}
          value={value}
          onChange={onChange}
          organizationId="org-1"
          factoryId="factory-1"
          modelOnly
          allValues={{ credentials: { source: "subscription" } }}
        />
      </MemoryRouter>
    );
    const view = render(picker(""));
    expect(useSelectableLLMModels).toHaveBeenCalledWith("org-1", {
      factoryId: "factory-1",
      sources: ["subscription"],
      enabled: true,
    });
    expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("Default");
    expect(screen.getByTestId("field-model-hosted-model")).not.toHaveTextContent("gpt-5.4");
    expect(onChange).not.toHaveBeenCalled();
    const user = userEvent.setup();
    await user.click(screen.getByTestId("field-model-hosted-model"));
    expect(screen.getByRole("menuitem", { name: "gpt-5.4" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "gpt-6.2-astra" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: /gpt-4o/ })).not.toBeInTheDocument();
    await user.click(screen.getByRole("menuitem", { name: "gpt-6.2-sol" }));
    expect(onChange).toHaveBeenCalledWith("gpt-6.2-sol");
    view.rerender(picker("gpt-6.2-sol"));
    expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("gpt-6.2-sol");
  });
});

describe("Claude subscription model picker", () => {
  const claudeModels = ["sonnet", "opus", "haiku"].map((id) => selectableModel("subscription", "anthropic", id));

  it("shows catalog names and saves the selected subscription model ID", async () => {
    // API-key models must not leak in, and a workspace without API keys must still get a usable list.
    mockSelectableModels([
      selectableModel("subscription", "anthropic", "sonnet", "Claude Sonnet 5"),
      selectableModel("subscription", "anthropic", "claude-opus-5-5", "Claude Opus 5.5"),
      selectableModel("byok", "anthropic", "claude-opus-5-4"),
      selectableModel("subscription", "openai", "gpt-native"),
    ]);
    const onChange = vi.fn();
    const user = userEvent.setup();
    renderField(
      <HostedModelFieldRenderer
        field={createField("anthropic")}
        value="sonnet"
        onChange={onChange}
        organizationId="org-1"
        factoryId="factory-1"
        modelOnly
        allValues={{ credentials: { source: "subscription" } }}
      />,
    );
    expect(useSelectableLLMModels).toHaveBeenCalledWith("org-1", {
      factoryId: "factory-1",
      sources: ["subscription"],
      enabled: true,
    });
    const trigger = screen.getByTestId("field-model-hosted-model");
    expect(trigger).toBeEnabled();
    expect(trigger).toHaveTextContent("Claude Sonnet 5");
    expect(trigger).not.toHaveTextContent("unavailable");
    await user.click(trigger);
    expect(screen.queryByRole("menuitem", { name: /opus 5-4/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "gpt-native" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("menuitem", { name: "Claude Opus 5.5" }));
    expect(onChange).toHaveBeenCalledWith("claude-opus-5-5");
  });

  it("offers the effective default model's efforts and clears an incompatible effort when the model changes", async () => {
    mockSelectableModels(
      [{ ...selectableModel("subscription", "anthropic", "sonnet", "Claude Sonnet"), thinkingLevels: ["high"] }],
      ["medium", "xhigh", "max"],
    );
    const onValuesChange = vi.fn();
    const user = userEvent.setup();
    const picker = (value: string, thinkingLevel?: string) => (
      <MemoryRouter>
        <HostedModelFieldRenderer
          field={createField()}
          value={value}
          onChange={vi.fn()}
          onValuesChange={onValuesChange}
          organizationId="org-1"
          allValues={{ credentials: { source: "subscription" }, thinkingLevel }}
        />
      </MemoryRouter>
    );
    const view = render(picker(""));
    const trigger = screen.getByTestId("field-model-hosted-model");
    await user.click(trigger);
    await user.hover(screen.getByTestId("field-model-hosted-thinking"));
    expect(await screen.findByRole("menuitem", { name: "Extra high" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "High" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("menuitem", { name: "Max" }));
    expect(onValuesChange).toHaveBeenLastCalledWith({ model: undefined, thinkingLevel: "max" });

    view.rerender(picker("", "max"));
    await user.hover(screen.getByTestId("field-model-hosted-model-list"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Claude Sonnet" }));
    expect(onValuesChange).toHaveBeenLastCalledWith({ model: "sonnet", thinkingLevel: undefined });

    view.rerender(picker("sonnet"));
    await user.hover(screen.getByTestId("field-model-hosted-thinking"));
    expect(await screen.findByRole("menuitem", { name: "High" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Max" })).not.toBeInTheDocument();
  });

  it("keeps a saved effort visible and resettable while the catalog lacks capabilities", async () => {
    mockSelectableModels(claudeModels);
    const onValuesChange = vi.fn();
    const user = userEvent.setup();
    renderField(
      <HostedModelFieldRenderer
        field={createField()}
        value="sonnet"
        onChange={vi.fn()}
        onValuesChange={onValuesChange}
        organizationId="org-1"
        allValues={{ credentials: { source: "subscription" }, thinkingLevel: "max" }}
      />,
    );
    const trigger = screen.getByTestId("field-model-hosted-model");
    expect(trigger).toHaveAccessibleName(/Max/);
    expect(onValuesChange).not.toHaveBeenCalled();
    await user.click(trigger);
    await user.hover(screen.getByTestId("field-model-hosted-thinking"));
    const useDefault = await screen.findByRole("menuitem", { name: "Default" });
    expect(screen.queryByRole("menuitem", { name: "Low" })).not.toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Max" })).not.toBeInTheDocument();
    fireEvent.click(useDefault);
    expect(onValuesChange.mock.calls).toEqual([[{ model: "sonnet", thinkingLevel: undefined }]]);
  });

  it.each([
    ["max", undefined],
    ["xhigh", undefined],
    ["high", "high"],
  ])("handles saved %s effort when switching to a model without reported effort levels", async (effort, expected) => {
    mockSelectableModels([
      { ...selectableModel("subscription", "anthropic", "opus"), thinkingLevels: ["high", "xhigh", "max"] },
      selectableModel("subscription", "anthropic", "sonnet"),
    ]);
    const onValuesChange = vi.fn();
    const user = userEvent.setup();
    renderField(
      <HostedModelFieldRenderer
        field={createField()}
        value="opus"
        onChange={vi.fn()}
        onValuesChange={onValuesChange}
        organizationId="org-1"
        allValues={{ credentials: { source: "subscription" }, thinkingLevel: effort }}
      />,
    );

    await user.click(screen.getByTestId("field-model-hosted-model"));
    await user.hover(screen.getByTestId("field-model-hosted-model-list"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "sonnet" }));
    expect(onValuesChange).toHaveBeenLastCalledWith({ model: "sonnet", thinkingLevel: expected });
  });

  it("warns in Claude terms when the saved model is not offered", () => {
    mockSelectableModels(claudeModels);
    renderField(
      <HostedModelFieldRenderer
        field={createField("anthropic")}
        value="gpt-5.4"
        onChange={vi.fn()}
        organizationId="org-1"
        modelOnly
        allValues={{ credentials: { source: "subscription" } }}
      />,
    );
    expect(screen.getByRole("status")).toHaveTextContent("Your Claude subscription cannot run this model.");
  });
});

describe("workspace policy replacement", () => {
  for (const scenario of [
    {
      source: "hosted",
      field: createSuperPlaneField(),
      excluded: "hosted::openai::excluded",
      allowed: "hosted::openai::permitted",
      provider: "openai",
      id: "permitted",
      label: "openai/permitted",
    },
    {
      source: "byok",
      field: createField(),
      excluded: "claude-sonnet-4-6",
      allowed: "claude-opus-5-5",
      provider: "anthropic",
      id: "claude-opus-5-5",
      label: "opus 5-5",
    },
    {
      source: "subscription",
      field: createField("openai"),
      excluded: "native-excluded",
      allowed: "native-permitted",
      provider: "openai",
      id: "native-permitted",
      label: "native-permitted",
    },
  ] as const) {
    it(`requires replacement of an excluded saved ${scenario.source} model`, async () => {
      mockSelectableModels([selectableModel(scenario.source, scenario.provider, scenario.id)]);
      const onChange = vi.fn();
      const user = userEvent.setup();
      renderField(
        <HostedModelFieldRenderer
          field={scenario.field}
          value={scenario.excluded}
          onChange={onChange}
          organizationId="org-1"
          modelOnly
          allValues={{ credentials: { source: scenario.source } }}
        />,
      );
      const trigger = screen.getByTestId("field-model-hosted-model");
      expect(trigger).toHaveTextContent("unavailable");
      expect(screen.getByRole(scenario.source === "subscription" ? "status" : "alert")).toHaveTextContent(
        scenario.source === "subscription"
          ? "Your Codex account cannot run this model. Choose an available model here or for a specific task."
          : "Select an available model to replace the saved model.",
      );
      if (scenario.source === "subscription") {
        expect(trigger).not.toHaveAttribute("aria-invalid");
      } else {
        expect(trigger).toHaveAttribute("aria-invalid", "true");
      }
      expect(onChange).not.toHaveBeenCalled();
      await user.click(trigger);
      expect(screen.queryByRole("menuitem", { name: scenario.excluded })).not.toBeInTheDocument();
      await user.click(screen.getByRole("menuitem", { name: scenario.label }));
      expect(onChange).toHaveBeenCalledWith(scenario.allowed);
    });
  }
});
