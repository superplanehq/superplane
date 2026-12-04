import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactElement } from "react";
import { MemoryRouter, Route, Routes } from "react-router";
import { beforeAll, beforeEach, describe, expect, it, vi } from "bun:test";
import type { ConfigurationField } from "@/api-client";
import { useOrganizationWorkspaceUsage } from "@/hooks/useOrganizationWorkspaceUsage";
import { useSelectableLLMModels } from "@/hooks/useSelectableLLMModels";
import { HostedModelFieldRenderer } from "./HostedModelFieldRenderer";

const useCanvasMock = vi.hoisted(() =>
  vi.fn((): { data: { metadata?: { factoryId?: string } } | undefined; isPending: boolean } => ({
    data: undefined,
    isPending: false,
  })),
);

vi.mock("@/hooks/useSelectableLLMModels", () => ({
  useSelectableLLMModels: vi.fn(),
}));

vi.mock("@/hooks/useOrganizationWorkspaceUsage", () => ({
  useOrganizationWorkspaceUsage: vi.fn(),
}));

vi.mock("@/hooks/useCanvasData", () => ({
  useCanvas: useCanvasMock,
}));

function createField(provider = "anthropic"): ConfigurationField {
  return {
    name: "model",
    label: "Model",
    type: "hosted-model",
    placeholder: "Select a model",
    typeOptions: { hostedModel: { provider } },
  };
}

function createSuperPlaneField(): ConfigurationField {
  return {
    name: "model",
    label: "Model",
    type: "hosted-model",
    placeholder: "Instance SuperPlane agent model",
    typeOptions: { hostedModel: { provider: "all" } },
  };
}

function mockSelectableModels(
  data: Array<{
    source: { id: string; name: string };
    provider: { id: string; name: string };
    model: { id: string; name: string };
    key: string;
    label: string;
  }>,
  options: { isLoading?: boolean; isError?: boolean } = {},
) {
  vi.mocked(useSelectableLLMModels).mockImplementation((_organizationId, queryOptions) => {
    const sources = queryOptions?.sources;
    const listed = sources
      ? data.filter((item) => sources.includes(item.source.id as "hosted" | "byok" | "subscription"))
      : data;
    return {
      data: listed,
      isLoading: options.isLoading ?? false,
      isError: options.isError ?? false,
    } as unknown as ReturnType<typeof useSelectableLLMModels>;
  });
}

function selectableModel(
  source: "hosted" | "byok" | "subscription",
  provider: string,
  id: string,
): {
  source: { id: string; name: string };
  provider: { id: string; name: string };
  model: { id: string; name: string };
  key: string;
  label: string;
} {
  const label =
    source === "subscription" || provider === "openrouter" || provider === "custom" ? id : `${provider}/${id}`;
  return {
    source: { id: source, name: source === "hosted" ? "SuperPlane" : "Your keys" },
    provider: { id: provider, name: provider },
    model: { id, name: id },
    key: `${source}::${provider}::${id}`,
    label,
  };
}

function mockWorkspaceUsage(value: {
  data: { defaultHostedProvider?: string; defaultHostedModel?: string };
  isLoading: boolean;
}) {
  vi.mocked(useOrganizationWorkspaceUsage).mockReturnValue(
    value as unknown as ReturnType<typeof useOrganizationWorkspaceUsage>,
  );
}

async function selectFlyoutOption(user: ReturnType<typeof userEvent.setup>, parentTestId: string, optionName: string) {
  await user.hover(screen.getByTestId(parentTestId));
  fireEvent.click(await screen.findByRole("menuitem", { name: optionName }));
}

function expectClosedThinkingWord(modelName: string, thinkingWord: string) {
  const control = screen.getByTestId("field-model-hosted-model");
  const name = control.querySelector(".truncate");
  const word = control.querySelector(".text-muted-foreground");

  expect(name).toHaveTextContent(modelName);
  expect(name).not.toHaveTextContent(thinkingWord);
  expect(word).toHaveTextContent(thinkingWord);
  expect(word).toHaveClass("ml-auto", "shrink-0", "text-[11px]", "text-muted-foreground");
  expect(word?.nextElementSibling?.tagName).toBe("svg");
}

function renderField(ui: ReactElement, path = "/") {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/:organizationId/apps/:appId" element={ui} />
        <Route path="*" element={ui} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("HostedModelFieldRenderer", () => {
  beforeAll(() => {
    Element.prototype.hasPointerCapture ??= () => false;
    Element.prototype.setPointerCapture ??= () => {};
    Element.prototype.releasePointerCapture ??= () => {};
    Element.prototype.scrollIntoView ??= () => {};
  });

  beforeEach(() => {
    useCanvasMock.mockReset();
    useCanvasMock.mockReturnValue({ data: undefined, isPending: false });
    mockSelectableModels([
      selectableModel("byok", "anthropic", "claude-sonnet-4-6"),
      selectableModel("byok", "openai", "gpt-5"),
      selectableModel("byok", "openrouter", "moonshotai/kimi-k2.6"),
      selectableModel("hosted", "anthropic", "claude-sonnet-4-6"),
      selectableModel("hosted", "openai", "gpt-5"),
      selectableModel("hosted", "openrouter", "moonshotai/kimi-k2.6"),
    ]);
    mockWorkspaceUsage({
      data: { defaultHostedProvider: "anthropic", defaultHostedModel: "claude-sonnet-4-6" },
      isLoading: false,
    });
  });

  it("shows organization BYOK models for a provider runner without waiting for credentials", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();

    renderField(<HostedModelFieldRenderer field={createField()} value="" onChange={onChange} organizationId="org-1" />);

    expect(useSelectableLLMModels).toHaveBeenCalledWith("org-1", {
      factoryId: undefined,
      sources: ["byok"],
      enabled: true,
    });
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();

    await user.click(screen.getByTestId("field-model-hosted-model"));
    expect(screen.getByTestId("field-model-hosted-model-list")).toHaveTextContent("Model");
    expect(screen.getByTestId("field-model-hosted-thinking")).toHaveTextContent("Thinking");
    expect(screen.queryByRole("menuitem", { name: "openai/gpt-5" })).not.toBeInTheDocument();

    await selectFlyoutOption(user, "field-model-hosted-model-list", "sonnet 4-6");
    expect(onChange).toHaveBeenCalledWith("claude-sonnet-4-6");
  });

  it("shows the allowlisted Claude model for an alias without saving it", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    mockSelectableModels([selectableModel("byok", "anthropic", "claude-opus-5-5")]);

    renderField(
      <HostedModelFieldRenderer field={createField()} value="opus" onChange={onChange} organizationId="org-1" />,
    );

    expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("opus 5-5");
    expect(onChange).not.toHaveBeenCalled();

    await user.click(screen.getByTestId("field-model-hosted-model"));
    await user.hover(screen.getByTestId("field-model-hosted-model-list"));
    expect(await screen.findByRole("menuitem", { name: "opus 5-5" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "opus" })).not.toBeInTheDocument();
  });

  it("explains when organization BYOK models cannot load", () => {
    mockSelectableModels([], { isError: true });

    renderField(<HostedModelFieldRenderer field={createField()} value="" onChange={vi.fn()} organizationId="org-1" />);

    expect(screen.getByText("Unable to load models. Try again.")).toBeInTheDocument();
  });

  it("explains when no organization BYOK models are selected", () => {
    mockSelectableModels([]);

    renderField(<HostedModelFieldRenderer field={createField()} value="" onChange={vi.fn()} organizationId="org-1" />);

    expect(
      screen.getByText(
        "No models are available for this provider. Select models in Workspace Models or connect a provider in Integrations.",
      ),
    ).toBeInTheDocument();
  });

  it.each([
    { name: "read-only with options", readOnly: true, modelOnly: false, hasOptions: true },
    { name: "read-only model-only with no options", readOnly: true, modelOnly: true, hasOptions: false },
    { name: "model-and-thinking with no options", readOnly: false, modelOnly: false, hasOptions: false },
  ])("disables a saved model picker: $name", ({ readOnly, modelOnly, hasOptions }) => {
    if (!hasOptions) mockSelectableModels([]);
    renderField(
      <HostedModelFieldRenderer
        field={createField()}
        value="claude-sonnet-4-6"
        onChange={vi.fn()}
        organizationId="org-1"
        readOnly={readOnly}
        modelOnly={modelOnly}
      />,
    );
    expect(screen.getByTestId("field-model-hosted-model")).toBeDisabled();
    fireEvent.pointerDown(screen.getByText(/^sonnet 4-6/), { button: 0, ctrlKey: false });
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });

  it("clears a saved model with no options in model-only mode and preserves thinking", async () => {
    mockSelectableModels([]);
    const user = userEvent.setup();
    const onValuesChange = vi.fn();
    renderField(
      <HostedModelFieldRenderer
        field={createField()}
        value="claude-sonnet-4-6"
        onChange={vi.fn()}
        onValuesChange={onValuesChange}
        allValues={{ model: "claude-sonnet-4-6", thinkingLevel: "high" }}
        organizationId="org-1"
        modelOnly
      />,
    );
    expect(screen.getByTestId("field-model-hosted-model")).toBeEnabled();
    await user.click(screen.getByTestId("field-model-hosted-model"));
    await user.click(screen.getByRole("menuitem", { name: "Use default model" }));
    expect(onValuesChange).toHaveBeenCalledWith({ model: undefined, thinkingLevel: "high" });
  });

  it("waits for the canvas factory before it loads organization BYOK models", () => {
    useCanvasMock.mockReturnValue({ data: undefined, isPending: true });

    renderField(
      <HostedModelFieldRenderer field={createField()} value="" onChange={vi.fn()} organizationId="org-1" />,
      "/org-1/apps/canvas-1",
    );

    expect(screen.getByText("Loading models...")).toBeInTheDocument();
    expect(useSelectableLLMModels).toHaveBeenCalledWith("org-1", {
      factoryId: undefined,
      sources: ["byok"],
      enabled: false,
    });
  });

  it("uses an explicit factory when the route has no canvas", () => {
    useCanvasMock.mockReturnValue({ data: undefined, isPending: true });

    renderField(
      <HostedModelFieldRenderer
        field={createField()}
        value=""
        onChange={vi.fn()}
        organizationId="org-1"
        factoryId="factory-9"
      />,
      "/org-1/apps/canvas-1",
    );

    expect(screen.queryByText("Loading models...")).not.toBeInTheDocument();
    expect(useSelectableLLMModels).toHaveBeenCalledWith("org-1", {
      factoryId: "factory-9",
      sources: ["byok"],
      enabled: true,
    });
  });

  it("loads organization BYOK models for the canvas factory", () => {
    useCanvasMock.mockReturnValue({ data: { metadata: { factoryId: "factory-1" } }, isPending: false });

    renderField(
      <HostedModelFieldRenderer
        field={createField()}
        value="claude-sonnet-4-6"
        onChange={vi.fn()}
        organizationId="org-1"
      />,
      "/org-1/apps/canvas-1",
    );

    expect(screen.getByTestId("field-model-hosted-model")).toBeInTheDocument();
    expect(useSelectableLLMModels).toHaveBeenCalledWith("org-1", {
      factoryId: "factory-1",
      sources: ["byok"],
      enabled: true,
    });
  });

  it("lists every allowlisted SuperPlane model as provider/model", async () => {
    const user = userEvent.setup();

    renderField(
      <HostedModelFieldRenderer field={createSuperPlaneField()} value="" onChange={vi.fn()} organizationId="org-1" />,
    );

    expect(useSelectableLLMModels).toHaveBeenCalledWith("org-1", {
      factoryId: undefined,
      sources: ["hosted"],
      enabled: true,
    });
    await user.click(screen.getByTestId("field-model-hosted-model"));
    await user.hover(screen.getByTestId("field-model-hosted-model-list"));
    expect(await screen.findByRole("menuitem", { name: "anthropic/claude-sonnet-4-6" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "openai/gpt-5" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "moonshotai/kimi-k2.6" })).toBeInTheDocument();
  });

  it("selects the instance SuperPlane agent model by default", () => {
    mockWorkspaceUsage({
      data: { defaultHostedProvider: "openai", defaultHostedModel: "gpt-5" },
      isLoading: false,
    });

    const onChange = vi.fn();
    renderField(
      <HostedModelFieldRenderer field={createSuperPlaneField()} value="" onChange={onChange} organizationId="org-1" />,
    );

    expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("openai/gpt-5");
    expect(onChange).not.toHaveBeenCalled();
  });

  it("loads the hosted union list for the SuperPlane node factory", () => {
    useCanvasMock.mockReturnValue({ data: { metadata: { factoryId: "factory-1" } }, isPending: false });

    renderField(
      <HostedModelFieldRenderer field={createSuperPlaneField()} value="" onChange={vi.fn()} organizationId="org-1" />,
      "/org-1/apps/canvas-1",
    );

    expect(useSelectableLLMModels).toHaveBeenCalledWith("org-1", {
      factoryId: "factory-1",
      sources: ["hosted"],
      enabled: true,
    });
  });

  it("keeps an unset SuperPlane model when only thinking changes", async () => {
    const user = userEvent.setup();
    const onValuesChange = vi.fn();

    renderField(
      <HostedModelFieldRenderer
        field={createSuperPlaneField()}
        value=""
        onChange={vi.fn()}
        onValuesChange={onValuesChange}
        allValues={{}}
        organizationId="org-1"
      />,
    );

    expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("anthropic/claude-sonnet-4-6");
    await user.click(screen.getByTestId("field-model-hosted-model"));
    await selectFlyoutOption(user, "field-model-hosted-thinking", "High");
    expect(onValuesChange).toHaveBeenCalledWith({ model: undefined, thinkingLevel: "high" });
    expect(screen.getByTestId("field-model-hosted-model-list")).toBeInTheDocument();
  });

  it("saves the displayed model when only thinking changes", async () => {
    const user = userEvent.setup();
    const onValuesChange = vi.fn();
    mockSelectableModels([selectableModel("byok", "anthropic", "claude-opus-5-5")]);

    renderField(
      <HostedModelFieldRenderer
        field={createField()}
        value="opus"
        onChange={vi.fn()}
        onValuesChange={onValuesChange}
        allValues={{ model: "opus" }}
        organizationId="org-1"
      />,
    );

    expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("opus 5-5");
    await user.click(screen.getByTestId("field-model-hosted-model"));
    await selectFlyoutOption(user, "field-model-hosted-thinking", "High");
    expect(onValuesChange).toHaveBeenCalledWith({ model: "claude-opus-5-5", thinkingLevel: "high" });
  });

  it("keeps an empty BYOK model when only thinking changes", async () => {
    const user = userEvent.setup();
    const onValuesChange = vi.fn();

    renderField(
      <HostedModelFieldRenderer
        field={createField()}
        value=""
        onChange={vi.fn()}
        onValuesChange={onValuesChange}
        allValues={{}}
        organizationId="org-1"
      />,
    );

    expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("sonnet 4-6");
    await user.click(screen.getByTestId("field-model-hosted-model"));
    await selectFlyoutOption(user, "field-model-hosted-thinking", "High");
    expect(onValuesChange).toHaveBeenCalledWith({ model: undefined, thinkingLevel: "high" });
  });

  it("shows the thinking word beside the closed model name", () => {
    const cases = [
      [{}, "Default"],
      [{ thinkingLevel: "low" }, "Low"],
      [{ thinkingLevel: "medium" }, "Medium"],
      [{ thinkingLevel: "high" }, "High"],
    ] as const;

    for (const [extra, word] of cases) {
      const view = renderField(
        <HostedModelFieldRenderer
          field={createField()}
          value="claude-sonnet-4-6"
          onChange={vi.fn()}
          allValues={{ model: "claude-sonnet-4-6", ...extra }}
          organizationId="org-1"
        />,
      );

      expectClosedThinkingWord("sonnet 4-6", word);
      view.unmount();
    }
  });

  it("writes thinkingLevel next to the model", async () => {
    const user = userEvent.setup();
    const onValuesChange = vi.fn();

    renderField(
      <HostedModelFieldRenderer
        field={createField()}
        value="claude-sonnet-4-6"
        onChange={vi.fn()}
        onValuesChange={onValuesChange}
        allValues={{ model: "claude-sonnet-4-6" }}
        organizationId="org-1"
      />,
    );

    expect(screen.getByTestId("field-model-hosted-model")).toHaveTextContent("sonnet 4-6");
    await user.click(screen.getByTestId("field-model-hosted-model"));
    await selectFlyoutOption(user, "field-model-hosted-thinking", "High");
    expect(onValuesChange).toHaveBeenCalledWith({ model: "claude-sonnet-4-6", thinkingLevel: "high" });
  });

  it("offers Codex effort levels for OpenAI models", async () => {
    const user = userEvent.setup();
    const onValuesChange = vi.fn();
    mockSelectableModels([selectableModel("byok", "openai", "gpt-5.4")]);

    renderField(
      <HostedModelFieldRenderer
        field={createField("openai")}
        value="gpt-5.4"
        onChange={vi.fn()}
        onValuesChange={onValuesChange}
        allValues={{ model: "gpt-5.4" }}
        organizationId="org-1"
      />,
    );

    await user.click(screen.getByTestId("field-model-hosted-model"));
    await selectFlyoutOption(user, "field-model-hosted-thinking", "Extra high");
    expect(onValuesChange).toHaveBeenCalledWith({ model: "gpt-5.4", thinkingLevel: "xhigh" });
  });

  it("uses a flat model-only menu and preserves Codex effort when the model changes", async () => {
    const user = userEvent.setup();
    const onValuesChange = vi.fn();
    mockSelectableModels([
      selectableModel("byok", "openai", "gpt-5.4"),
      selectableModel("byok", "openai", "gpt-5.3-codex"),
    ]);
    renderField(
      <HostedModelFieldRenderer
        field={createField("openai")}
        value="gpt-5.4"
        onChange={vi.fn()}
        onValuesChange={onValuesChange}
        allValues={{ model: "gpt-5.4", thinkingLevel: "xhigh" }}
        organizationId="org-1"
        modelOnly
      />,
    );
    await user.click(screen.getByTestId("field-model-hosted-model"));
    expect(screen.queryByTestId("field-model-hosted-thinking")).not.toBeInTheDocument();
    await user.click(screen.getByRole("menuitem", { name: "openai/gpt-5.3-codex" }));
    expect(onValuesChange).toHaveBeenCalledWith({ model: "gpt-5.3-codex", thinkingLevel: "xhigh" });
  });

  it("clears thinkingLevel when Default is selected", async () => {
    const user = userEvent.setup();
    const onValuesChange = vi.fn();

    renderField(
      <HostedModelFieldRenderer
        field={createField()}
        value="claude-sonnet-4-6"
        onChange={vi.fn()}
        onValuesChange={onValuesChange}
        allValues={{ model: "claude-sonnet-4-6", thinkingLevel: "high" }}
        organizationId="org-1"
      />,
    );

    await user.click(screen.getByTestId("field-model-hosted-model"));
    await selectFlyoutOption(user, "field-model-hosted-thinking", "Default");
    expect(onValuesChange).toHaveBeenCalledWith({ model: "claude-sonnet-4-6", thinkingLevel: undefined });
  });

  it("lists the custom provider allowlist on an OpenRouter agent", async () => {
    const user = userEvent.setup();
    const onValuesChange = vi.fn();
    mockSelectableModels([
      selectableModel("byok", "openrouter", "openrouter-only"),
      selectableModel("byok", "custom", "muse-spark-1.3-contributor"),
    ]);

    renderField(
      <HostedModelFieldRenderer
        field={createField("openrouter")}
        value="deepseek-flash"
        onChange={vi.fn()}
        onValuesChange={onValuesChange}
        allValues={{ llmProvider: "custom", model: "deepseek-flash" }}
        organizationId="org-1"
      />,
    );

    await user.click(screen.getByTestId("field-model-hosted-model"));
    await user.hover(screen.getByTestId("field-model-hosted-model-list"));
    expect(await screen.findByRole("menuitem", { name: "muse-spark-1.3-contributor" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "openrouter-only" })).not.toBeInTheDocument();

    await selectFlyoutOption(user, "field-model-hosted-model-list", "muse-spark-1.3-contributor");
    expect(onValuesChange).toHaveBeenCalledWith({
      model: "muse-spark-1.3-contributor",
      thinkingLevel: undefined,
    });
  });
});
