import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "bun:test";

import type { ColumnAutomation } from "../lib/columnAutomations";
import { ColumnAutomationRows } from "./ColumnAutomationRows";
import { AutomationRowContext } from "./AutomationRowContext";

const GITHUB_INTAKE: ColumnAutomation = {
  id: "intake-github",
  kind: "intake",
  name: "GitHub issues",
  trigger: "On GitHub issue",
  action: "Create a task",
  iconSrc: "",
  iconAlt: "GitHub",
  health: "healthy",
  runningCount: 0,
  catalogId: "github-issues",
};

const ANALYSIS: ColumnAutomation = {
  ...GITHUB_INTAKE,
  id: "analysis",
  kind: "analysis",
  name: "Task analysis",
  catalogId: "analysis",
};

describe("ColumnAutomationRows", () => {
  it("does not start an automation drag outside stage editing", () => {
    render(<ColumnAutomationRows title="Backlog" automations={[GITHUB_INTAKE]} rowCount={1} testId="rows" />);

    const dataTransfer = { setData: vi.fn() };
    expect(fireEvent.dragStart(screen.getByRole("listitem"), { dataTransfer })).toBe(false);
    expect(dataTransfer.setData).not.toHaveBeenCalled();
  });

  it.each(["run", "pending-run", "settings"])("does not start a card drag from %s", (action) => {
    const move = { start: vi.fn(), end: vi.fn(), keyboard: vi.fn() };
    const automation = { ...GITHUB_INTAKE, canRunNow: true };
    render(
      <AutomationRowContext.Provider value={{ move }}>
        <ColumnAutomationRows
          title="Backlog"
          automations={[automation]}
          rowCount={1}
          testId="rows"
          onRowAction={vi.fn()}
          onRun={vi.fn()}
          runPending={action === "pending-run"}
        />
      </AutomationRowContext.Provider>,
    );

    const run = screen.getByRole("button", { name: "Run GitHub issues" });
    const origin =
      action === "settings"
        ? screen.getByTestId("rows-settings-intake-github")
        : action === "pending-run"
          ? run.parentElement!
          : run;
    fireEvent.mouseDown(origin);
    const row = screen.getByRole("listitem");
    const dataTransfer = { setData: vi.fn() };
    expect(fireEvent.dragStart(row, { dataTransfer })).toBe(false);
    fireEvent.dragEnd(row);
    expect(move.start).not.toHaveBeenCalled();
    expect(move.end).not.toHaveBeenCalled();
    expect(dataTransfer.setData).not.toHaveBeenCalled();
  });

  it("lists one sentence per automation", () => {
    render(<ColumnAutomationRows title="Backlog" automations={[GITHUB_INTAKE, ANALYSIS]} rowCount={2} testId="rows" />);

    const list = screen.getByRole("list", { name: "Backlog automations" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows.map((row) => row.textContent)).toEqual(["Listens to GitHub issues", "Plans new tasks"]);
  });

  it("pads short columns with blank slots so every header keeps the same height", () => {
    render(<ColumnAutomationRows title="Done" automations={[GITHUB_INTAKE]} rowCount={3} testId="rows" />);

    expect(screen.getAllByRole("listitem")).toHaveLength(1);
    expect(screen.getAllByTestId("rows-blank")).toHaveLength(2);
  });

  it("names the empty state when the column has no automation", () => {
    render(<ColumnAutomationRows title="Review" automations={[]} rowCount={2} testId="rows" />);

    expect(screen.getByTestId("rows-empty")).toHaveTextContent("No automations");
    expect(screen.queryByRole("button", { name: "Add automation for Review" })).not.toBeInTheDocument();
    expect(screen.getAllByTestId("rows-blank")).toHaveLength(1);
  });

  it("offers Add automation when the empty row can open a picker", async () => {
    const user = userEvent.setup();
    const onAdd = vi.fn();
    render(<ColumnAutomationRows title="Review" automations={[]} rowCount={1} onAdd={onAdd} testId="rows" />);

    await user.click(screen.getByRole("button", { name: "Add automation for Review" }));
    expect(onAdd).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("rows-empty")).toHaveTextContent("Add automation");
  });

  it("marks an automation that needs repair", () => {
    render(
      <ColumnAutomationRows
        title="Backlog"
        automations={[{ ...GITHUB_INTAKE, health: "needs-repair" }]}
        rowCount={1}
        testId="rows"
      />,
    );

    expect(screen.getByTestId("rows-needs-repair-intake-github")).toBeInTheDocument();
  });

  it("opens the automation when the row is clicked", async () => {
    const user = userEvent.setup();
    const onRowAction = vi.fn();
    render(
      <ColumnAutomationRows
        title="Backlog"
        automations={[GITHUB_INTAKE]}
        rowCount={1}
        onRowAction={onRowAction}
        testId="rows"
      />,
    );

    await user.click(screen.getByRole("button", { name: "Open automation: GitHub issues" }));
    expect(onRowAction).toHaveBeenCalledWith(GITHUB_INTAKE, "settings");
    expect(screen.queryByTestId("rows-menu-intake-github")).not.toBeInTheDocument();
    expect(screen.queryByTestId("column-automations-popup")).not.toBeInTheDocument();
    expect(screen.getByTestId("rows-settings-intake-github")).toBeInTheDocument();
    expect(screen.getByTestId("rows-row-intake-github").className).toContain("hover:bg-black/10");
  });

  it("starts a backlog schedule from the play button without opening settings", async () => {
    const user = userEvent.setup();
    const onRun = vi.fn();
    const onRowAction = vi.fn();
    const automation = { ...GITHUB_INTAKE, id: "hello", name: "Add Hello Worlds to README", canRunNow: true };
    render(
      <ColumnAutomationRows
        title="Backlog"
        automations={[automation, ANALYSIS]}
        rowCount={2}
        onRowAction={onRowAction}
        onRun={onRun}
        testId="rows"
      />,
    );

    const run = screen.getByRole("button", { name: "Run Add Hello Worlds to README" });
    const settings = screen.getByTestId("rows-settings-hello");
    expect(run.compareDocumentPosition(settings) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Run Task analysis" })).not.toBeInTheDocument();
    await user.click(run);
    expect(onRun).toHaveBeenCalledWith(automation);
    expect(onRowAction).not.toHaveBeenCalled();
  });

  it("shows every automation that is starting as busy", () => {
    const first = { ...GITHUB_INTAKE, id: "first", name: "First", canvasId: "canvas-1", canRunNow: true };
    const second = { ...GITHUB_INTAKE, id: "second", name: "Second", canvasId: "canvas-2", canRunNow: true };
    const idle = { ...GITHUB_INTAKE, id: "idle", name: "Idle", canvasId: "canvas-3", canRunNow: true };
    const pending = new Set(["canvas-1", "canvas-2"]);
    render(
      <AutomationRowContext.Provider
        value={{ onRun: vi.fn(), runningAutomationId: "canvas-1", isRunPending: (id) => pending.has(id) }}
      >
        <ColumnAutomationRows title="Backlog" automations={[first, second, idle]} rowCount={3} testId="rows" />
      </AutomationRowContext.Provider>,
    );

    expect(screen.getByRole("button", { name: "Run First" })).toHaveAttribute("aria-busy", "true");
    expect(screen.getByRole("button", { name: "Run Second" })).toHaveAttribute("aria-busy", "true");
    expect(screen.getByRole("button", { name: "Run Idle" })).toHaveAttribute("aria-busy", "false");
  });

  it("hides the settings icon when the row cannot open settings", () => {
    render(<ColumnAutomationRows title="Backlog" automations={[GITHUB_INTAKE]} rowCount={1} testId="rows" />);

    expect(screen.queryByTestId("rows-settings-intake-github")).not.toBeInTheDocument();
  });

  it("does not draw a box around the rows", () => {
    render(<ColumnAutomationRows title="Backlog" automations={[GITHUB_INTAKE]} rowCount={1} testId="rows" />);

    expect(screen.getByTestId("rows").className).not.toMatch(/border|rounded-md|bg-background/);
  });
});
