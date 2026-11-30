import { beforeEach, describe, expect, it, vi } from "bun:test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import type { FactoriesFactory } from "@/api-client";
import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";
import { FactoryLineEditPage } from "./FactoryLineEditPage";

const updateLine = vi.fn();
const createLine = vi.fn();
vi.mock("@/hooks/usePageTitle", () => ({ usePageTitle: vi.fn() }));
vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ canAct: () => true }) }));
vi.mock("@/hooks/useFactoryData", () => ({
  useFactoryAutomations: () => ({ data: [{ id: "runner", name: "Implement" }], isLoading: false }),
  useUpdateFactoryLine: () => ({ mutateAsync: updateLine, isPending: false }),
  useCreateFactoryLine: () => ({ mutateAsync: createLine, isPending: false }),
}));
vi.mock("@/hooks/useCanvasData", () => ({
  useCanvas: () => ({ data: { spec: { nodes: [{ id: "start", name: "Start", type: "TYPE_TRIGGER" }] } } }),
}));
vi.mock("@/lib/toast", () => ({ showErrorToast: vi.fn(), showSuccessToast: vi.fn() }));

const factory: FactoriesFactory = {
  id: "factory",
  key: "SP",
  name: "Delivery",
  lines: [
    {
      id: "line",
      name: "Main",
      steps: [{ type: "runApp", app: { app: "runner", entrypoint: "start" }, maxParallelism: 10 }],
    },
  ],
};

function page(managed: boolean) {
  const workspace = { ...factory, configurationSource: { enabled: managed, status: managed ? "failed" : "disabled" } };
  return (
    <MemoryRouter>
      <FactoriesLayoutContext.Provider
        value={{
          organizationId: "org",
          factoryId: "factory",
          factoryKey: "SP",
          factory: workspace,
          factories: [workspace],
          openCreateWorkOrder: vi.fn(),
        }}
      >
        <FactoryLineEditPage />
      </FactoriesLayoutContext.Provider>
    </MemoryRouter>
  );
}

describe("managed line editing", () => {
  beforeEach(() => {
    updateLine.mockReset().mockResolvedValue({});
    createLine.mockReset();
  });

  it("saves line name and parallelism while keeping runner bindings locked", async () => {
    render(page(true));
    const user = userEvent.setup();
    expect(screen.getByRole("combobox", { name: "Automation" })).toBeDisabled();
    expect(screen.getByRole("combobox", { name: "Trigger" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Add step" })).toBeDisabled();
    const name = screen.getByLabelText("Line name");
    const parallelism = screen.getByRole("spinbutton", { name: "Max parallelism" });
    await user.clear(name);
    await user.type(name, "Release");
    await user.clear(parallelism);
    await user.type(parallelism, "20");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(updateLine).toHaveBeenCalledWith({
        lineId: "line",
        name: "Release",
        steps: [{ type: "runApp", app: { app: "runner", entrypoint: "start" }, maxParallelism: 20 }],
      }),
    );
  });

  it("rejects unsaved runner membership changes when sync starts in an open form", async () => {
    const view = render(page(false));
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Add step" }));
    view.rerender(page(true));
    for (const remove of screen.getAllByRole("button", { name: "Remove" })) expect(remove).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(updateLine).not.toHaveBeenCalled();
    expect(createLine).not.toHaveBeenCalled();
  });
});
