import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "bun:test";
import { SettingsView } from "./View";

describe("Canvas settings managed configuration", () => {
  it("requires discarding a pending rename after sync locks it, then saves the description", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn().mockResolvedValue(undefined);
    const props = {
      initialValues: { name: "Review", description: "Original" },
      canUpdateCanvas: true,
      isSaving: false,
      onSave,
    };
    const view = render(<SettingsView {...props} />);
    await user.clear(screen.getByRole("textbox", { name: "App name" }));
    await user.type(screen.getByRole("textbox", { name: "App name" }), "Pending rename");
    await user.clear(screen.getByRole("textbox", { name: "Description" }));
    await user.type(screen.getByRole("textbox", { name: "Description" }), "Updated description");

    view.rerender(<SettingsView {...props} canRenameCanvas={false} nameReadOnlyReason="Managed from GitHub" />);
    expect(screen.getByRole("textbox", { name: "App name" })).toBeDisabled();
    expect(screen.getByRole("textbox", { name: "Description" })).toBeEnabled();
    await user.click(screen.getByRole("button", { name: "Save Changes" }));
    expect(onSave).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Discard name change" }));
    await user.click(screen.getByRole("button", { name: "Save Changes" }));
    expect(onSave).toHaveBeenCalledWith({ name: "Review", description: "Updated description" });
  });
});
