import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "bun:test";
import { CreateWorkOrderRequestDialog } from "./CreateWorkOrderRequestDialog";
import type { WorkOrderRefinementModelSelection } from "./WorkOrderRefinementModelSelect";

vi.mock("./WorkOrderDescriptionEditor", () => ({
  WorkOrderDescriptionEditor: () => <textarea id="work-order-description-input" />,
}));

const modelSelection = {
  defaultModel: "sonnet",
  options: [
    { value: "sonnet", label: "Claude Sonnet" },
    { value: "opus", label: "Claude Opus" },
  ],
};

function renderDialog(selection: WorkOrderRefinementModelSelection = modelSelection, initialModel?: string) {
  const onCreate = vi.fn();
  const view = render(
    <CreateWorkOrderRequestDialog
      open
      description="Refunds fail."
      maxLength={5000}
      onClose={vi.fn()}
      onDescriptionChange={vi.fn()}
      onCreate={onCreate}
      modelSelection={selection}
      initialModel={initialModel}
    />,
  );
  return { ...view, onCreate };
}

describe("Request composer refinement model", () => {
  afterEach(cleanup);

  it("inherits Grok Build settings until the user explicitly chooses a model", async () => {
    const user = userEvent.setup();
    const { onCreate } = renderDialog({
      provider: "cursor",
      defaultModel: "composer-2.5",
      options: [
        { value: "composer-2.5", label: "Composer 2.5" },
        { value: "other", label: "Other" },
      ],
    });
    const create = screen.getByTestId("create-work-order-request-create");
    await user.click(create);
    expect(onCreate.mock.calls[0][0].model).toBeUndefined();
    await user.click(screen.getByRole("button", { name: /Model: Composer 2.5/ }));
    await user.click(screen.getByRole("menuitem", { name: "Composer 2.5" }));
    await user.click(create);
    expect(onCreate.mock.calls[1][0].model).toBe("composer-2.5");
    await user.click(screen.getByRole("button", { name: /Model: Composer 2.5/ }));
    await user.type(screen.getByRole("textbox", { name: "Search models" }), "other{Enter}");
    await user.click(create);
    expect(onCreate).toHaveBeenLastCalledWith(expect.objectContaining({ model: "other" }));
  });

  it("includes a different model and omits it when the phase default is selected again", async () => {
    const user = userEvent.setup();
    const { onCreate } = renderDialog();
    await user.click(screen.getByRole("button", { name: "Model: Claude Sonnet" }));
    await user.click(screen.getByRole("menuitemradio", { name: "Claude Opus" }));
    await user.click(screen.getByTestId("create-work-order-request-create"));
    expect(onCreate).toHaveBeenLastCalledWith({ title: "Refunds fail.", description: "Refunds fail.", model: "opus" });
    await user.click(screen.getByRole("button", { name: "Model: Claude Opus" }));
    await user.click(screen.getByRole("menuitemradio", { name: "Claude Sonnet" }));
    await user.click(screen.getByTestId("create-work-order-request-create"));
    expect(onCreate).toHaveBeenLastCalledWith({ title: "Refunds fail.", description: "Refunds fail." });
  });

  it.each([
    ["Auto", "auto-smart"],
    ["Auto (standard)", "auto"],
  ])("sends the model ID for %s", async (label, model) => {
    const user = userEvent.setup();
    const { onCreate } = renderDialog({
      provider: "cursor",
      defaultModel: "auto-smart",
      options: [
        { value: "auto-smart", label: "Auto" },
        { value: "auto", label: "Auto" },
      ],
    });
    await user.click(screen.getByRole("button", { name: "Model: Auto" }));
    await user.click(screen.getByRole("menuitem", { name: label }));
    await user.click(screen.getByTestId("create-work-order-request-create"));
    expect(onCreate.mock.lastCall?.[0].model).toBe(model);
  });

  it.each([true, false])("does not send an override when models are unavailable (loading: %s)", async (isLoading) => {
    const onCreate = vi.fn();
    render(
      <CreateWorkOrderRequestDialog
        open
        description="Refunds fail."
        maxLength={5000}
        onClose={vi.fn()}
        onDescriptionChange={vi.fn()}
        onCreate={onCreate}
        initialModel="opus"
        modelSelection={{ defaultModel: "sonnet", options: isLoading ? modelSelection.options : [], isLoading }}
      />,
    );
    expect(screen.getByRole("button", { name: /^Model:/ })).toBeDisabled();
    await userEvent.setup().click(screen.getByTestId("create-work-order-request-create"));
    expect(onCreate).toHaveBeenCalledWith({ title: "Refunds fail.", description: "Refunds fail." });
  });
});
