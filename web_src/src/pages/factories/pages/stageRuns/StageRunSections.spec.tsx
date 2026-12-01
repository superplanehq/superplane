import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, mock } from "bun:test";
import { columnAutomationRowsSubheader } from "../columnAutomationRowsSubheader";
import { StageRunSections } from "./StageRunSections";
import { StageRunResults } from "./StageRunSummary";
import { StageRunsProvider } from "./StageRunsProvider";
import { StageRunsContext, type StageRunsContextValue } from "./stageRunsContext";

const stageRunDesign = { current: false };
mock.module("@/hooks/useStageRunDesign", () => ({ useStageRunDesign: () => stageRunDesign.current }));

function context(): StageRunsContextValue {
  return {
    organizationId: "org",
    factoryId: "factory",
    factoryKey: "workspace",
    stages: [{ key: "backlog", name: "Backlog" }],
    summaries: [],
    loading: false,
    error: false,
    retry: mock(),
    now: Date.now(),
    activeOpen: {},
    setActiveOpen: mock(),
    openHistory: mock(),
    openRun: mock(),
    openTask: mock(),
    newTasks: {},
  };
}

describe("stage execution navigation", () => {
  it("keeps run, created-task, and full-history actions separate", () => {
    const board = context();
    const task = { id: "task", title: "Fix imports", number: "42" };
    board.summaries = [
      {
        stageKey: "backlog",
        activeCount: 5,
        runs: [
          {
            run: { id: "run", createdAt: new Date().toISOString() },
            automationName: "ESLint",
            status: "running",
            createdTasks: [task],
          },
        ],
      },
    ];
    const view = render(
      <StageRunsContext.Provider value={board}>
        <StageRunSections title="Backlog" stageKey="backlog" count={1}>
          {null}
        </StageRunSections>
      </StageRunsContext.Provider>,
    );
    fireEvent.click(screen.getByRole("button", { name: /^Open ESLint run/ }));
    expect(board.openRun).toHaveBeenCalledWith("run");
    fireEvent.click(screen.getByRole("button", { name: "Open task · Fix imports" }));
    expect(board.openTask).toHaveBeenCalledWith(task);
    expect(board.openRun).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "View all 5 runs →" }));
    expect(board.openHistory).toHaveBeenCalledWith("backlog", true);

    view.rerender(
      <StageRunsContext.Provider value={{ ...board, activeOpen: { backlog: false } }}>
        <StageRunSections title="Backlog" stageKey="backlog" count={1}>
          {null}
        </StageRunSections>
      </StageRunsContext.Provider>,
    );
    expect(screen.getByRole("button", { name: "Active runs 5" })).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("button", { name: /^Open ESLint run/ })).not.toBeInTheDocument();
  });

  it("retains every created task when the execution subsequently fails", () => {
    const board = context();
    render(
      <StageRunsContext.Provider value={board}>
        <StageRunResults
          run={{
            status: "failed",
            run: { state: "STATE_FINISHED", errors: ["Checkout timed out"] },
            createdTasks: [
              { id: "one", title: "First task" },
              { id: "two", title: "Second task" },
            ],
          }}
        />
      </StageRunsContext.Provider>,
    );
    expect(screen.getByRole("alert")).toHaveTextContent("Checkout timed out");
    const links = screen.getAllByRole("button", { name: "Open task →" });
    expect(links).toHaveLength(2);
    fireEvent.click(links[1]);
    expect(board.openTask).toHaveBeenCalledWith(expect.objectContaining({ id: "two" }));
  });

  it("does not present an unknown terminal outcome as no task created", () => {
    const board = context();
    render(
      <StageRunsContext.Provider value={board}>
        <StageRunResults run={{ status: "completed", taskOutcome: "unknown", run: { state: "STATE_FINISHED" } }} />
      </StageRunsContext.Provider>,
    );
    expect(screen.queryByText("No task created")).not.toBeInTheDocument();
    expect(screen.getByText("Task outcome unavailable")).toBeVisible();
  });

  it("keeps an empty stage's automations open without offering collapse", () => {
    render(
      <StageRunsContext.Provider value={context()}>
        {columnAutomationRowsSubheader({
          title: "Backlog",
          stageKey: "backlog",
          automations: [],
          rowCount: 1,
          disclosure: { open: false, setOpen: mock(), contentId: "automations" },
          testId: "rows",
        })}
      </StageRunsContext.Provider>,
    );
    const toggle = screen.getByRole("button", { name: "Collapse automations for Backlog" });
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(toggle).toBeDisabled();
  });

  it("keeps the previous board when the stage runs flag is off", () => {
    stageRunDesign.current = false;
    render(
      <StageRunsProvider
        organizationId="org"
        factoryId="factory"
        factoryKey="workspace"
        stages={[]}
        onOpenWorkOrder={mock()}
      >
        <StageRunSections title="Backlog" stageKey="backlog" count={1}>
          <p>Automation rows</p>
        </StageRunSections>
      </StageRunsProvider>,
    );
    expect(screen.getByText("Automation rows")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Backlog run history" })).not.toBeInTheDocument();
  });
});
