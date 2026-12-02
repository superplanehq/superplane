import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { DraftStartModelSelect } from "./pages/work-order-split-run/DraftStartModelSelect";
import { MobileDraftStartModelSelect } from "./mobile/MobileDraftStartModelSelect";
import { FactoryTaskContext } from "./factoryTaskContext";

const update = vi.fn();
let savedFastMode = false;
let supportsFastMode = true;
vi.mock("@/hooks/useFactoryData", () => ({
  useWorkOrder: () => ({ data: { codexFastMode: savedFastMode } }),
  useUpdateWorkOrder: () => ({ mutate: update, isPending: false }),
}));
vi.mock("@/hooks/useFactoryLineRunnerModels", () => ({
  useFactoryLineRunnerModels: () => ({
    data: { models: [{ id: "native-codex-model", supportsFastMode }] },
  }),
}));

describe("Task fast mode", () => {
  beforeEach(() => {
    update.mockClear();
    savedFastMode = false;
    supportsFastMode = true;
  });

  it.each(["desktop", "mobile"])("saves and restores the subscription preference on %s", async (surface) => {
    const user = userEvent.setup();
    const Selector = surface === "mobile" ? MobileDraftStartModelSelect : DraftStartModelSelect;
    const props = {
      organizationId: "org",
      factoryId: "workspace",
      orderId: surface === "mobile" ? undefined : "task",
      lineName: "ship",
      defaults: {
        values: { model: "native-codex-model" },
        isLoading: false,
        isError: false,
        retry: vi.fn(),
      },
      onChange: vi.fn(),
    };
    const view = () => (
      <FactoryTaskContext.Provider value={{ orderId: "task" }}>
        <Selector {...props} />
      </FactoryTaskContext.Provider>
    );
    const { rerender } = render(view());
    await user.click(screen.getByTestId("split-run-draft-model"));
    const checkbox = screen.getByRole("menuitemcheckbox", { name: /Fast mode/ });
    expect(checkbox).not.toBeChecked();
    await user.click(checkbox);
    expect(update).toHaveBeenCalledWith({ orderId: "task", codexFastMode: true }, expect.anything());

    savedFastMode = true;
    rerender(view());
    await user.click(screen.getByTestId("split-run-draft-model"));
    expect(screen.getByRole("menuitemcheckbox", { name: /Fast mode/ })).toBeChecked();
    await user.click(screen.getByRole("menuitemcheckbox", { name: /Fast mode/ }));
    expect(update).toHaveBeenLastCalledWith({ orderId: "task", codexFastMode: false }, expect.anything());

    supportsFastMode = false;
    rerender(view());
    await user.click(screen.getByTestId("split-run-draft-model"));
    expect(screen.queryByRole("menuitemcheckbox", { name: /Fast mode/ })).not.toBeInTheDocument();
  });
});
