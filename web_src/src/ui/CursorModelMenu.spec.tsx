import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import { cursorModelPicker } from "@/lib/cursorModelPicker";
import { MobileDraftStartModelSelect } from "@/pages/factories/mobile/MobileDraftStartModelSelect";
import { CursorModelSelect } from "./CursorModelMenu";

it.each(["mobile", "field"])("navigates between variants, search results, and reset on %s", async (layout) => {
  const user = userEvent.setup();
  const onChange = vi.fn();
  const reset = vi.fn();
  const models = [{ id: "composer", name: "Composer", cursorVariants: [{ id: "effort-high", name: "High effort" }] }];
  render(
    layout === "mobile" ? (
      <MobileDraftStartModelSelect
        model="composer"
        catalog={{ models, catalogStatus: "ready" }}
        defaults={{ values: {}, isLoading: false, isError: false, retry: vi.fn() }}
        onChange={onChange}
      />
    ) : (
      <CursorModelSelect picker={cursorModelPicker(models, "composer")} onChange={onChange} onReset={reset} />
    ),
  );
  screen.getByRole("button").focus();
  await user.keyboard("{Enter}");
  const search = await screen.findByRole("textbox", { name: "Search models" });
  expect(search).toHaveFocus();
  await user.keyboard("{ArrowUp}");
  const variant = screen.getByRole("menuitem", { name: layout === "mobile" ? "High effort" : /^Variant/ });
  expect(variant).toHaveFocus();
  await user.keyboard("{ArrowDown}{ArrowDown}");
  expect(screen.getByRole("menuitem", { name: "Composer" })).toHaveFocus();
  await user.keyboard("{ArrowUp}");
  expect(search).toHaveFocus();
  await user.keyboard("{Shift>}{Tab}{/Shift}");
  expect(variant).toHaveFocus();
  await user.keyboard("{Tab}missing{ArrowDown}");
  expect(
    screen.getByRole("menuitem", { name: layout === "mobile" ? "Use defaults" : "Use default model" }),
  ).toHaveFocus();
  await user.keyboard("{Enter}");
  if (layout === "mobile") expect(onChange).toHaveBeenCalledWith({});
  else expect(reset).toHaveBeenCalled();
});
