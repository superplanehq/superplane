import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "bun:test";
import { FactoryLineForm } from "./FactoryLineForm";

vi.mock("@/hooks/useCanvasData", () => ({ useCanvas: () => ({}) }));

describe("FactoryLineForm configuration updates", () => {
  it.each([false, true])("refreshes clean input and preserves dirty input: dirty=%s", async (dirty) => {
    const onSave = vi.fn(async () => {});
    const props = {
      organizationId: "org",
      apps: [{ id: "automation", name: "Build" }],
      initialName: "Saved line",
      isSaving: false,
      submitLabel: "Save",
      errorMessage: "Could not save the line.",
      onSave,
    };
    const view = render(<FactoryLineForm {...props} />);
    const name = screen.getByLabelText("Line name");
    if (dirty) fireEvent.change(name, { target: { value: "My draft" } });

    view.rerender(<FactoryLineForm {...props} initialName="Updated line" />);
    await waitFor(() => expect(name).toHaveValue(dirty ? "My draft" : "Updated line"));
    const save = screen.getByRole("button", { name: "Save" });
    if (dirty) {
      expect(screen.getByRole("alert")).toBeVisible();
      expect(save).toBeDisabled();
      expect(onSave).not.toHaveBeenCalled();
      return;
    }
    await userEvent.setup().click(save);
    await waitFor(() => expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ name: "Updated line" })));
  });
});
