import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { DraftStartModelSelect } from "./DraftStartModelSelect";
import { MobileDraftStartModelSelect } from "../../mobile/MobileDraftStartModelSelect";
import type { DraftStartSelection } from "./draftStartModel";
import { SplitRunReview } from "./SplitRunReview";
import { splitRunFixtureForWorkOrder } from "./splitRunMocks";
import { DRAFT_WORK_ORDER } from "../../__fixtures__/factoryPageResponses";
import { TooltipProvider } from "@/ui/tooltip";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

let catalog = [{ id: "openai/gpt-6.1-sol", name: "GPT 6.1 Sol" }];
type Thinking = { supportedEffortLevels?: string[] };
let thinkingByModel: Record<string, Thinking> | undefined;
let defaultThinking: Thinking | undefined;

function Selector({ disabled = false }: { disabled?: boolean }) {
  const [selection, onChange] = useState<DraftStartSelection>({});
  return (
    <DraftStartModelSelect
      {...selection}
      catalog={{ models: catalog }}
      defaults={{
        values: { model: "openai/gpt-6.1-sol", thinkingLevel: "xhigh" },
        isLoading: false,
        isError: false,
        retry: vi.fn(),
      }}
      onChange={onChange}
      disabled={disabled}
      appearance="labeled"
    />
  );
}

async function choose(user: ReturnType<typeof userEvent.setup>, field: string, name: string) {
  await user.hover(screen.getByTestId(field));
  fireEvent.click(await screen.findByRole("menuitem", { name }));
}

describe("SplitRunReview draft model select", () => {
  beforeEach(() => {
    catalog = [{ id: "openai/gpt-6.1-sol", name: "GPT 6.1 Sol" }];
    thinkingByModel = undefined;
    defaultThinking = undefined;
  });
  it("shows saved defaults next to Start and preserves independent choices", async () => {
    const user = userEvent.setup();
    catalog.push({ id: "openai/gpt-6.2-sol", name: "GPT 6.2 Sol" });
    render(
      <QueryClientProvider client={new QueryClient()}>
        <TooltipProvider>
          <SplitRunReview
            footer={splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER).footer}
            onStart={vi.fn()}
            modelSelect={<Selector />}
          />
        </TooltipProvider>
      </QueryClientProvider>,
    );
    const trigger = screen.getByTestId("split-run-draft-model");
    expect(trigger).toHaveAccessibleName("Model: GPT 6.1 Sol (Default) · Thinking: Extra high (Default)");
    await user.click(trigger);
    expect(screen.getByTestId("split-run-draft-model-list")).toHaveTextContent("ModelGPT 6.1 Sol");
    expect(screen.getByTestId("split-run-draft-thinking")).toHaveTextContent("ThinkingExtra high");
    expect(screen.queryByRole("menuitem", { name: "Use defaults" })).not.toBeInTheDocument();
    await choose(user, "split-run-draft-model-list", "GPT 6.2 Sol");
    expect(trigger).toHaveAccessibleName(/GPT 6.2 Sol.*Thinking: Extra high \(Default\)/);
    expect(screen.getByRole("menuitem", { name: "Use defaults" })).toBeInTheDocument();
    await user.hover(screen.getByTestId("split-run-draft-thinking"));
    expect(await screen.findByRole("menuitem", { name: "Default (Extra high)" })).toBeInTheDocument();
    await choose(user, "split-run-draft-thinking", "Low");
    expect(trigger).toHaveAccessibleName(/Thinking: Low$/);
    await choose(user, "split-run-draft-model-list", "Default (GPT 6.1 Sol)");
    expect(trigger).toHaveAccessibleName(/Default.*Thinking: Low$/);
    await user.click(screen.getByRole("menuitem", { name: "Use defaults" }));
    expect(trigger).toHaveAccessibleName(/Extra high \(Default\)/);
    await user.click(trigger);
    expect(screen.queryByRole("menuitem", { name: "Use defaults" })).not.toBeInTheDocument();
  });

  it.each(["desktop", "mobile"])("keeps same-name choices readable and selectable on %s", async (surface) => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    const model = "openai/gpt-6.1-sol";
    catalog = [
      { id: `hosted::openrouter::${model}`, name: model },
      { id: `byok::openrouter::${model}`, name: model },
      { id: `hosted::openai::gpt-6.1-sol`, name: model },
      { id: model, name: model },
      { id: "hosted::openrouter::vendor/unique", name: "hosted::openrouter::vendor/unique" },
    ];
    function Choices() {
      const [selection, setSelection] = useState<DraftStartSelection>({});
      const props = {
        ...selection,
        catalog: { models: catalog },
        defaults: {
          values: { model: catalog[0].id, thinkingLevel: "high" },
          isLoading: false,
          isError: false,
          retry: vi.fn(),
        },
        onChange: (next: DraftStartSelection) => {
          setSelection(next);
          onChange(next);
        },
      };
      return surface === "mobile" ? <MobileDraftStartModelSelect {...props} /> : <DraftStartModelSelect {...props} />;
    }
    render(<Choices />);
    const trigger = screen.getByTestId("split-run-draft-model");
    await user.click(trigger);
    if (surface === "mobile") {
      expect(screen.getByText(`Model — ${model} (Hosted · OpenRouter)`)).toBeInTheDocument();
      expect(screen.getByText("Thinking — High")).toBeInTheDocument();
    }
    expect(screen.queryByRole("menuitem", { name: "Use defaults" })).not.toBeInTheDocument();
    for (const [index, qualifier] of ["Hosted · OpenRouter", "API key", "Hosted · OpenAI", "Line runner"].entries()) {
      const label = `${model} (${qualifier})`;
      if (surface === "desktop") await choose(user, "split-run-draft-model-list", label);
      else await user.click(screen.getByRole("menuitem", { name: label }));
      expect(onChange).toHaveBeenLastCalledWith({ model: catalog[index].id, thinkingLevel: undefined });
      expect(trigger).toHaveAccessibleName(`Model: ${label} · Thinking: High (Default)`);
      if (surface === "mobile") await user.click(trigger);
      expect(screen.getByRole("menuitem", { name: "Use defaults" })).toBeInTheDocument();
    }
    expect(screen.getByRole("menuitem", { name: "vendor/unique" })).toBeInTheDocument();
    await user.click(screen.getByRole("menuitem", { name: "Use defaults" }));
    expect(onChange).toHaveBeenLastCalledWith({});
    await user.click(trigger);
    expect(screen.queryByRole("menuitem", { name: "Use defaults" })).not.toBeInTheDocument();
  });

  it("disables the selector when Start is disabled", () => {
    render(<Selector disabled />);
    expect(screen.getByTestId("split-run-draft-model")).toBeDisabled();
  });

  it.each(["desktop", "mobile"])("keeps classic Auto and the smart Cost variant selectable on %s", async (surface) => {
    const user = userEvent.setup();
    const Component = surface === "mobile" ? MobileDraftStartModelSelect : DraftStartModelSelect;
    const models = [
      { id: "default", name: "Auto" },
      { id: "claude-opus-5-5", name: "Claude Opus 5.5" },
      { id: "composer-2.5", name: "Composer 2.5" },
      {
        id: "auto-smart",
        name: "Auto",
        cursorVariants: [
          { id: "optimize_for=balanced", name: "Auto Balance", isDefault: true },
          { id: "optimize_for=cost", name: "Auto Cost" },
          { id: "optimize_for=intelligence", name: "Auto Intelligence" },
        ],
      },
      { id: "grok-4.7", name: "Grok 4.7" },
    ];
    const onChange = vi.fn();
    const props = {
      catalog: { models, catalogStatus: "ready", effectiveDefaultModelId: "auto-smart" },
      defaults: { values: { model: "auto-smart" }, isLoading: false, isError: false, retry: vi.fn() },
      onChange,
    };
    const view = render(<Component {...props} />);
    const trigger = screen.getByTestId("split-run-draft-model");
    await user.click(trigger);
    if (surface === "desktop") await user.hover(screen.getByTestId("split-run-draft-model-list"));
    const cursor = within(await screen.findByRole("group", { name: "Grok Build Models" }));
    const other = within(screen.getByRole("group", { name: "Other Models" }));
    expect(cursor.getByRole("menuitem", { name: "Grok 4.7" })).toBeVisible();
    expect(cursor.getByRole("menuitem", { name: "Composer 2.5" })).toBeVisible();
    expect(other.getByRole("menuitem", { name: "Claude Opus 5.5" })).toBeVisible();
    expect(screen.getByRole("menuitem", { name: "Auto Balance" })).toBeVisible();
    fireEvent.click(screen.getByRole("menuitem", { name: "Classic Auto Cost" }));
    expect(onChange).toHaveBeenLastCalledWith({ model: "default" });
    if (surface === "mobile") await user.click(trigger);
    const search = screen.getByRole("textbox", { name: "Search models" });
    fireEvent.change(search, { target: { value: "opus" } });
    expect(screen.queryByRole("group", { name: "Grok Build Models" })).toBeNull();
    fireEvent.click(screen.getByRole("menuitem", { name: "Claude Opus 5.5" }));
    expect(onChange).toHaveBeenLastCalledWith({ model: "claude-opus-5-5", thinkingLevel: undefined });

    view.rerender(<Component {...props} model="auto-smart" cursorVariant="optimize_for=cost" />);
    expect(trigger).toHaveAccessibleName("Model: Auto Cost");
    if (surface === "mobile") await user.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Use default variant" }));
    expect(onChange).toHaveBeenLastCalledWith({ model: "auto-smart" });
    if (surface === "desktop") await user.hover(screen.getByRole("menuitem", { name: /Optimize For/ }));
    else await user.click(trigger);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Intelligence" }));
    expect(onChange).toHaveBeenLastCalledWith({ model: "auto-smart", cursorVariant: "optimize_for=intelligence" });
  });

  it.each(["desktop", "mobile"])("accepts the only available model when defaults fail on %s", async (surface) => {
    const user = userEvent.setup();
    const Component = surface === "mobile" ? MobileDraftStartModelSelect : DraftStartModelSelect;
    const onChange = vi.fn();
    render(
      <Component
        catalog={{
          models: [{ id: "composer", name: "Composer" }],
          catalogStatus: "ready",
          effectiveDefaultModelId: "composer",
        }}
        defaults={{ values: undefined, isLoading: false, isError: true, retry: vi.fn() }}
        onChange={onChange}
      />,
    );
    const trigger = screen.getByTestId("split-run-draft-model");
    expect(trigger).toHaveAccessibleName("Model: Composer (Default)");
    await user.click(trigger);
    expect(screen.queryByRole("menuitem", { name: "Retry Implementation defaults" })).not.toBeInTheDocument();
    if (surface === "desktop") await choose(user, "split-run-draft-model-list", "Composer");
    else await user.click(screen.getByRole("menuitem", { name: "Composer" }));
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ model: "composer" }));
  });

  it.each(["desktop", "mobile"])("keeps smart variants when only classic Auto supports Cost on %s", async (surface) => {
    const user = userEvent.setup();
    const Component = surface === "mobile" ? MobileDraftStartModelSelect : DraftStartModelSelect;
    const onChange = vi.fn();
    const models = [
      { id: "default", name: "Auto" },
      {
        id: "auto-smart",
        name: "Auto",
        cursorVariants: [
          { id: "optimize_for=balanced", name: "Auto Balance", isDefault: true },
          { id: "optimize_for=intelligence", name: "Auto Intelligence" },
        ],
      },
    ];
    render(
      <Component
        catalog={{ models, catalogStatus: "ready", effectiveDefaultModelId: "auto-smart" }}
        defaults={{ values: { model: "auto-smart" }, isLoading: false, isError: false, retry: vi.fn() }}
        onChange={onChange}
      />,
    );
    await user.click(screen.getByTestId("split-run-draft-model"));
    if (surface === "desktop") await user.hover(screen.getByRole("menuitem", { name: /Optimize For/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Intelligence" }));
    expect(onChange).toHaveBeenCalledWith({ model: "auto-smart", cursorVariant: "optimize_for=intelligence" });
    if (surface === "mobile") await user.click(screen.getByTestId("split-run-draft-model"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Cost" }));
    expect(onChange).toHaveBeenLastCalledWith({ model: "default" });
  });

  it("distinguishes models with the same display name by native ID", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    const models = ["composer-a", "composer-b"].map((id) => ({ id, name: "Composer" }));
    render(
      <MobileDraftStartModelSelect
        catalog={{ models, catalogStatus: "ready" }}
        defaults={{ values: { model: "composer-a" }, isLoading: false, isError: false, retry: vi.fn() }}
        onChange={onChange}
      />,
    );
    await user.click(screen.getByTestId("split-run-draft-model"));
    await user.type(screen.getByRole("textbox", { name: "Search models" }), "composer-b");
    await user.click(screen.getByRole("menuitem", { name: /composer-b/ }));
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ model: "composer-b" }));
  });

  it("can search and return to search using only the keyboard", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <DraftStartModelSelect
        catalog={{
          models: [
            { id: "composer", name: "Composer" },
            { id: "grok", name: "Grok" },
          ],
          catalogStatus: "ready",
        }}
        defaults={{ values: { model: "" }, isLoading: false, isError: false, retry: vi.fn() }}
        onChange={onChange}
      />,
    );
    screen.getByTestId("split-run-draft-model").focus();
    await user.keyboard("{Enter}{ArrowRight}");
    const search = await screen.findByRole("textbox", { name: "Search models" });
    expect(search).toHaveFocus();
    await user.keyboard("{ArrowUp}");
    expect(screen.getByRole("menuitem", { name: "Composer" })).toHaveFocus();
    await user.click(search);
    await user.keyboard("grok{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Grok" })).toHaveFocus();
    await user.keyboard("{ArrowUp}");
    expect(search).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(onChange).toHaveBeenCalledWith({ model: "grok" });
  });

  it("shows an unavailable Smart Auto mode and does not infer a shared mode from Implementation", async () => {
    const user = userEvent.setup();
    const models = [
      { id: "default", name: "Auto" },
      { id: "auto-smart", name: "Auto", cursorVariants: [{ id: "optimize_for=balanced", isDefault: true }] },
    ];
    const props = {
      catalog: { models, catalogStatus: "ready", effectiveDefaultModelId: "auto-smart" },
      defaults: {
        values: { model: "auto-smart", cursorVariant: "optimize_for=intelligence" },
        isLoading: false,
        isError: false,
        retry: vi.fn(),
      },
      onChange: vi.fn(),
    };
    const view = render(<DraftStartModelSelect {...props} />);
    const trigger = screen.getByTestId("split-run-draft-model");
    expect(trigger).toHaveAccessibleName("Model: Auto (Default)");
    await user.click(trigger);
    await choose(user, "split-run-draft-model-list", "Auto Balance");
    expect(props.onChange).toHaveBeenCalledWith({ model: "auto-smart", cursorVariant: undefined });
    await user.keyboard("{Escape}");
    view.rerender(<DraftStartModelSelect {...props} model="auto-smart" cursorVariant="optimize_for=intelligence" />);
    expect(trigger).toHaveAccessibleName(/Unavailable variant/);
    await user.click(trigger);
    expect(screen.getByRole("menuitem", { name: /Optimize For.*Unavailable variant/ })).toBeVisible();
  });

  it("offers only variants from the selected Grok Build model and clears the variant on model change", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    const models = [
      { id: "composer", name: "Composer", cursorVariants: [{ id: "effort-high", name: "High effort" }] },
      { id: "other", name: "Other model" },
    ];
    const props = {
      catalog: { models, catalogStatus: "ready", effectiveDefaultModelId: "composer" },
      defaults: { values: { model: "composer" }, isLoading: false, isError: false, retry: vi.fn() },
      onChange,
    };
    const view = render(<DraftStartModelSelect {...props} />);
    await user.click(screen.getByTestId("split-run-draft-model"));
    await choose(user, "split-run-draft-variant", "High effort");
    expect(onChange).toHaveBeenLastCalledWith({ model: "composer", cursorVariant: "effort-high" });
    view.rerender(<DraftStartModelSelect {...props} model="composer" cursorVariant="effort-high" />);
    await choose(user, "split-run-draft-model-list", "Other model");
    expect(onChange).toHaveBeenLastCalledWith({ model: "other", thinkingLevel: undefined });
    view.rerender(<DraftStartModelSelect {...props} model="other" />);
    expect(screen.queryByTestId("split-run-draft-variant")).toBeNull();
  });

  it.each(["desktop", "mobile"])(
    "keeps a removed Grok Build choice visible without offering thinking on %s",
    async (surface) => {
      const user = userEvent.setup();
      const Component = surface === "mobile" ? MobileDraftStartModelSelect : DraftStartModelSelect;
      const onChange = vi.fn();
      const models = [{ id: "composer", name: "Composer" }];
      const props = {
        catalog: { models, catalogStatus: "ready", effectiveDefaultModelId: "composer" },
        defaults: { values: { model: "" }, isLoading: false, isError: false, retry: vi.fn() },
        onChange,
      };
      const view = render(<Component {...props} />);
      const trigger = screen.getByTestId("split-run-draft-model");
      expect(trigger).toHaveAccessibleName(/Composer/);
      expect(trigger).not.toHaveAccessibleName(/Thinking/);
      view.rerender(<Component {...props} model="removed" />);
      expect(trigger).toHaveAccessibleName(/removed.*unavailable/);
      expect(onChange).not.toHaveBeenCalled();
      await user.click(trigger);
      expect(screen.queryByText(/Thinking/)).not.toBeInTheDocument();
      if (surface === "desktop") await choose(user, "split-run-draft-model-list", "Composer");
      else await user.click(screen.getByRole("menuitem", { name: "Composer" }));
      expect(onChange).toHaveBeenCalledWith({ model: "composer", thinkingLevel: undefined });
    },
  );

  it.each(["desktop", "mobile"])("uses the task model's reported thinking levels on %s", async (surface) => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    catalog = [
      { id: "opus", name: "Claude Opus 5.5" },
      { id: "haiku", name: "Claude Haiku" },
    ];
    defaultThinking = { supportedEffortLevels: ["low", "medium", "high", "xhigh", "max"] };
    thinkingByModel = { haiku: {} };
    const Component = surface === "mobile" ? MobileDraftStartModelSelect : DraftStartModelSelect;
    function Choices() {
      const [selection, setSelection] = useState<DraftStartSelection>({});
      return (
        <Component
          {...selection}
          catalog={{ models: catalog, thinkingByModel, defaultThinking }}
          defaults={{ values: { model: "opus" }, isLoading: false, isError: false, retry: vi.fn() }}
          onChange={(next) => {
            setSelection(next);
            onChange(next);
          }}
        />
      );
    }
    render(<Choices />);

    const trigger = screen.getByTestId("split-run-draft-model");
    await user.click(trigger);
    if (surface === "desktop") await user.hover(screen.getByTestId("split-run-draft-thinking"));
    expect(await screen.findByRole("menuitem", { name: "Extra high" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Default" })).toBeInTheDocument();

    const max = screen.getByRole("menuitem", { name: "Max" });
    if (surface === "desktop") {
      fireEvent.click(max);
      await choose(user, "split-run-draft-model-list", "Claude Haiku");
      await user.hover(screen.getByTestId("split-run-draft-thinking"));
    } else {
      await user.click(max);
      await user.click(trigger);
      await user.click(screen.getByRole("menuitem", { name: "Claude Haiku" }));
      await user.click(trigger);
    }
    expect(onChange).toHaveBeenNthCalledWith(1, { model: undefined, thinkingLevel: "max" });
    expect(onChange).toHaveBeenLastCalledWith({ model: "haiku", thinkingLevel: undefined });
    expect(await screen.findByRole("menuitem", { name: "Default" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Low" })).not.toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Max" })).not.toBeInTheDocument();
  });

  it.each(["desktop", "mobile"])("refreshes catalog labels and saved defaults on %s", async (surface) => {
    const model = catalog[0].id;
    const props = {
      catalog: { models: catalog },
      defaults: {
        values: { model, thinkingLevel: "high" },
        isLoading: false,
        isError: false,
        retry: vi.fn(),
      },
      onChange: vi.fn(),
    };
    const Component = surface === "mobile" ? MobileDraftStartModelSelect : DraftStartModelSelect;
    const { rerender } = render(<Component {...props} />);
    catalog = [{ id: model, name: "Updated model" }];
    rerender(
      <Component
        {...props}
        catalog={{ models: catalog }}
        defaults={{ ...props.defaults, values: { model, thinkingLevel: "low" } }}
      />,
    );
    expect(screen.getByTestId("split-run-draft-model")).toHaveAccessibleName(
      "Model: Updated model (Default) · Thinking: Low (Default)",
    );
    const user = userEvent.setup();
    await user.click(screen.getByTestId("split-run-draft-model"));
    if (surface === "desktop") await user.hover(screen.getByTestId("split-run-draft-model-list"));
    expect(await screen.findByRole("menuitem", { name: "Default (Updated model)" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Updated model" })).toBeInTheDocument();
  });

  describe.each(["desktop", "mobile"])("%s unresolved defaults", (surface) => {
    it.each([
      { model: "openai/gpt-6.1-sol", thinkingLevel: undefined },
      { model: undefined, thinkingLevel: "low" },
      { model: "openai/gpt-6.1-sol", thinkingLevel: "low" },
    ])("shows explicit choices with unavailable inherited fields: %j", (selection) => {
      const props = {
        ...selection,
        catalog: { models: catalog },
        defaults: { values: undefined, isLoading: false, isError: true, retry: vi.fn() },
        onChange: vi.fn(),
      };
      render(
        surface === "mobile" ? (
          <MobileDraftStartModelSelect {...props} />
        ) : (
          <DraftStartModelSelect {...props} appearance="labeled" />
        ),
      );
      const trigger = screen.getByTestId("split-run-draft-model");
      const modelLabel = selection.model ? "GPT 6.1 Sol" : "Implementation defaults unavailable";
      const thinkingLabel = selection.thinkingLevel ? "Low" : "Implementation defaults unavailable";
      expect(trigger).toHaveTextContent(`${modelLabel}· ${thinkingLabel}`);
      expect(trigger).toHaveAccessibleName(new RegExp(`Model: ${modelLabel}.*Thinking: ${thinkingLabel}`));
    });
  });

  it.each([false, true])(
    "shows unresolved defaults and retries without creating an override when failed=%s",
    async (isError) => {
      const retry = vi.fn();
      const onChange = vi.fn();
      render(
        <DraftStartModelSelect
          defaults={{ values: undefined, isLoading: !isError, isError, retry }}
          onChange={onChange}
          appearance="labeled"
        />,
      );
      const trigger = screen.getByTestId("split-run-draft-model");
      expect(trigger).toHaveAccessibleName(
        isError ? "Implementation defaults unavailable" : "Loading Implementation defaults",
      );
      await userEvent.setup().click(trigger);
      await userEvent.setup().click(screen.getByRole("menuitem", { name: "Retry Implementation defaults" }));
      expect(retry).toHaveBeenCalledTimes(1);
      expect(onChange).not.toHaveBeenCalled();
    },
  );
});
