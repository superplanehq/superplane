import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { MemoryRouter, useLocation } from "react-router";
import { useColumnAutomationRun } from "./useColumnAutomationRun";
import { customAutomationColumnAutomation } from "@/pages/factories/lib/customAutomationColumnAutomation";
import { ColumnAutomationRows } from "@/pages/factories/pages/ColumnAutomationRows";
import { AutomationRowContext } from "@/pages/factories/pages/AutomationRowContext";
import type { CustomAutomationMode } from "@/pages/factories/lib/customAutomation";

const mutateAsync = vi.fn();
const showErrorToast = vi.fn();
const settings = vi.fn();
const stageRunDesign = { current: true };
vi.mock("./useFactoryCustomAutomationData", () => ({ useRunFactoryCustomAutomation: () => ({ mutateAsync }) }));
vi.mock("./useStageRunDesign", () => ({ useStageRunDesign: () => stageRunDesign.current }));
vi.mock("@/lib/toast", () => ({ showErrorToast }));
beforeEach(() => {
  stageRunDesign.current = true;
  mutateAsync.mockReset();
  showErrorToast.mockReset();
  settings.mockReset();
});

function Board({
  runsOnTask = false,
  modes = ["manual"],
  names = ["Inspect repository"],
}: {
  runsOnTask?: boolean;
  modes?: CustomAutomationMode[];
  names?: string[];
}) {
  const run = useColumnAutomationRun("org", "factory", "workspace", "line");
  const location = useLocation();
  const automations = names.map(
    (name, index) =>
      customAutomationColumnAutomation(
        {
          id: index === 0 ? "verify-manual" : `verify-manual-${index}`,
          name,
          columnKey: "verify",
          customAutomationRunsOnTask: runsOnTask,
          customAutomationMode: modes[0],
          customAutomationTriggers: modes.map((mode) => ({ mode })),
        },
        [],
        () => 0,
      )!,
  );
  return (
    <AutomationRowContext.Provider value={run}>
      <ColumnAutomationRows
        title="Verify"
        automations={automations}
        rowCount={1}
        testId="verify"
        onRowAction={settings}
      />
      <output data-testid="location">{location.search}</output>
    </AutomationRowContext.Provider>
  );
}

describe("column manual run", () => {
  it("starts a mixed no-task Verify automation once and stays on the board", async () => {
    let finish!: (value: { runId: string }) => void;
    mutateAsync.mockImplementation(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    render(
      <MemoryRouter>
        <Board modes={["webhook", "manual"]} />
      </MemoryRouter>,
    );
    const play = screen.getByRole("button", { name: "Run Inspect repository" });
    fireEvent.click(play);
    expect(play).toBeDisabled();
    fireEvent.click(play);
    expect(mutateAsync).toHaveBeenCalledTimes(1);
    expect(mutateAsync).toHaveBeenCalledWith({ automationId: "verify-manual", workOrderId: "" });
    expect(settings).not.toHaveBeenCalled();
    await act(async () => finish({ runId: "run-1" }));
    const params = new URLSearchParams(screen.getByTestId("location").textContent!);
    expect(params.toString()).toBe("");
    expect(window.sessionStorage.getItem("factory-stage-run-starts:org:factory")).toContain("run-1");
  });

  it("opens the run page when stage runs are off", async () => {
    stageRunDesign.current = false;
    mutateAsync.mockResolvedValueOnce({ runId: "run-1" });
    render(
      <MemoryRouter>
        <Board />
      </MemoryRouter>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Run Inspect repository" }));
    await waitFor(() =>
      expect(new URLSearchParams(screen.getByTestId("location").textContent!).get("automationRun")).toBe("run-1"),
    );
  });

  it.each([
    { stageRuns: true, otherEnabled: true },
    { stageRuns: false, otherEnabled: false },
  ])("blocks other automations during a start only when stage runs are off", ({ stageRuns, otherEnabled }) => {
    stageRunDesign.current = stageRuns;
    mutateAsync.mockImplementation(() => new Promise(() => {}));
    render(
      <MemoryRouter>
        <Board names={["Inspect repository", "Check links"]} />
      </MemoryRouter>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Run Inspect repository" }));
    expect(screen.getByRole("button", { name: "Run Inspect repository" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Run Check links" }).hasAttribute("disabled")).toBe(!otherEnabled);
  });

  it("reports failure and permits retry", async () => {
    mutateAsync.mockRejectedValueOnce(new Error("failed")).mockResolvedValueOnce({ runId: "retry" });
    render(
      <MemoryRouter>
        <Board />
      </MemoryRouter>,
    );
    const play = screen.getByRole("button", { name: "Run Inspect repository" });
    fireEvent.click(play);
    await waitFor(() => expect(showErrorToast).toHaveBeenCalledTimes(1));
    expect(play).toBeEnabled();
    fireEvent.click(play);
    await waitFor(() =>
      expect(window.sessionStorage.getItem("factory-stage-run-starts:org:factory")).toContain("retry"),
    );
  });

  it.each([
    { runsOnTask: true, modes: ["manual"] },
    { runsOnTask: false, modes: ["webhook"] },
  ] as const)("keeps task-based and webhook-only runs off the column", ({ runsOnTask, modes }) => {
    render(
      <MemoryRouter>
        <Board runsOnTask={runsOnTask} modes={[...modes]} />
      </MemoryRouter>,
    );
    expect(screen.queryByRole("button", { name: "Run Inspect repository" })).not.toBeInTheDocument();
  });
});
