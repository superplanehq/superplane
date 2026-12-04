import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "bun:test";

import type { FactoriesFactoryStageRun } from "@/api-client";
import { ThemeProvider } from "@/contexts/ThemeProvider";
import { TooltipProvider } from "@/ui/tooltip";

import { TWO_HOURS_AGO } from "../../../__fixtures__/factoryPageIds";
import { stageRunTime } from "../../../lib/stageRunPresentation";
import { LiveHeaderSpendProvider } from "../liveHeaderSpendContext";
import { SPLIT_RUN_RUNNING } from "../splitRunMocks";
import { TaskRunsContext, type TaskRunsValue } from "../taskRuns/taskRunsContext";
import { AutomationsConsoleVariant } from "./AutomationsConsoleVariant";

function taskRun(id: string, stageKey: string, automationName: string, customName: string, minutesAgo: number) {
  const started = Date.now() - minutesAgo * 60_000;
  return {
    stageKey,
    automationName,
    trigger: "Webhook",
    status: "completed",
    run: {
      id,
      canvasId: `${id}-app`,
      state: "STATE_FINISHED",
      createdAt: new Date(started).toISOString(),
      finishedAt: new Date(started + 91_000).toISOString(),
      rootEvent: { id: `${id}-event`, nodeId: "on-webhook", customName },
    },
  } satisfies FactoriesFactoryStageRun;
}

function backlogPhase(id: string, componentName: string, appId: string) {
  return {
    id,
    name: "Analysis",
    status: "passed" as const,
    duration: "30s",
    startedAt: TWO_HOURS_AGO,
    componentName,
    appId,
    artifacts: [],
    stream: [],
    canvasSteps: [],
  };
}

function renderConsole(runs: FactoriesFactoryStageRun[] | null, fixture = SPLIT_RUN_RUNNING) {
  const value: TaskRunsValue = {
    organizationId: "org-1",
    factoryId: "factory-1",
    runs: runs ?? [],
    loadFailed: false,
    refreshing: false,
    canRetry: true,
    openRun: vi.fn(),
    runDetailsHref: () => undefined,
    refresh: async () => {},
  };
  const console = <AutomationsConsoleVariant fixture={fixture} source={fixture.source} />;
  const { unmount } = render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter>
        <ThemeProvider>
          <TooltipProvider>
            <LiveHeaderSpendProvider>
              {runs ? <TaskRunsContext.Provider value={value}>{console}</TaskRunsContext.Provider> : console}
            </LiveHeaderSpendProvider>
          </TooltipProvider>
        </ThemeProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return { openRun: value.openRun, unmount };
}

describe("AutomationsConsoleVariant task runs", () => {
  it("summarizes grouped agent runs and standalone deliveries in a finished Backlog", async () => {
    const user = userEvent.setup();
    const first = {
      ...backlogPhase("analysis-1", "Backlog analysis", "analysis-app"),
      name: "Initial analysis",
      columnKey: "backlog",
      status: "failed" as const,
    };
    const second = {
      ...backlogPhase("analysis-2", "Backlog analysis", "analysis-app"),
      name: "Follow-up analysis",
      columnKey: "backlog",
      startedAt: new Date(Date.now() - 70 * 60_000).toISOString(),
    };
    const { openRun } = renderConsole(
      [
        taskRun("comment-run", "backlog", "Comment on GitHub issue", "Issue #12", 90),
        taskRun("context-run", "backlog", "Refresh support context", "Webhook #7820", 80),
      ],
      { ...SPLIT_RUN_RUNNING, phases: [...SPLIT_RUN_RUNNING.phases, second, first] },
    );

    const backlog = within(screen.getByTestId("redesign-console-column-backlog"));
    expect(backlog.getByText("4", { exact: true })).toBeVisible();
    const summary = backlog.getByRole("button", { name: /Failed.*Initial analysis.*3 other runs/ });
    expect(summary).toHaveAttribute("aria-expanded", "false");
    expect(summary).toHaveTextContent(stageRunTime(first.startedAt));
    expect(backlog.queryByTestId("task-run-row-context-run")).not.toBeInTheDocument();

    await user.click(summary);

    expect(summary).toHaveAttribute("aria-expanded", "true");
    expect(backlog.getByTestId("task-run-row-comment-run")).toBeVisible();
    await user.click(backlog.getByTestId("task-run-row-context-run"));
    expect(openRun).toHaveBeenCalledWith("context-run");

    await user.click(backlog.getByRole("button", { name: "Toggle Backlog analysis details" }));
    await user.click(backlog.getByRole("button", { name: "Show run details" }));
    expect(backlog.getByRole("button", { name: "Toggle Initial analysis" })).toBeVisible();
    expect(backlog.getByRole("button", { name: "Toggle Follow-up analysis" })).toBeVisible();
  });

  it("aggregates two runs in one Backlog card but leaves a single run unwrapped", () => {
    const first = backlogPhase("analysis-1", "Backlog analysis", "analysis-app");
    const second = backlogPhase("analysis-2", "Backlog analysis", "analysis-app");
    const fixture = { ...SPLIT_RUN_RUNNING, phases: [...SPLIT_RUN_RUNNING.phases, first] };
    const backlog = () => within(screen.getByTestId("redesign-console-column-backlog"));
    const { unmount } = renderConsole([], fixture);
    expect(backlog().getByRole("button", { name: "Toggle Backlog analysis details" })).toBeVisible();
    expect(backlog().queryByTestId("backlog-runs-summary")).not.toBeInTheDocument();

    unmount();
    renderConsole([], { ...fixture, phases: [...fixture.phases, second] });
    expect(backlog().getByRole("button", { name: /1 other run/ })).toHaveAttribute("aria-expanded", "false");
  });

  it("keeps an active Backlog delivery visible after the task leaves Backlog", () => {
    const active = taskRun("context-run", "backlog", "Refresh support context", "Webhook #7820", 1);
    renderConsole([
      taskRun("comment-run", "backlog", "Comment on GitHub issue", "Issue #12", 90),
      { ...active, status: "running", run: { ...active.run, state: "STATE_STARTED", finishedAt: undefined } },
    ]);

    const backlog = within(screen.getByTestId("redesign-console-column-backlog"));
    expect(backlog.getByRole("button", { name: /Open run Refresh support context/ })).toHaveAccessibleDescription(
      /^Running · 1m/,
    );
    expect(backlog.queryByTestId("backlog-runs-summary")).not.toBeInTheDocument();
  });

  it("shows one row for each delivery of the same automation under its stage", () => {
    renderConsole([
      taskRun("ticket-814", "phase-0", "Sync support ticket", "Ticket 814", 20),
      taskRun("ticket-815", "phase-0", "Sync support ticket", "Ticket 815", 10),
    ]);

    const rows = within(screen.getByTestId("task-runs-timeline")).getAllByRole("button");
    expect(rows.map((row) => row.dataset.testid)).toEqual(["task-run-row-ticket-814", "task-run-row-ticket-815"]);
    expect(rows[0]).toHaveAccessibleDescription("Passed · 1m 31s");
    expect(screen.queryByTestId("backlog-runs-summary")).not.toBeInTheDocument();
  });

  it("keeps every Backlog card when the stage board redesign is off", () => {
    renderConsole(null, {
      ...SPLIT_RUN_RUNNING,
      phases: [
        ...SPLIT_RUN_RUNNING.phases,
        backlogPhase("analysis-1", "Backlog", "app-refund-backlog-analyzer"),
        backlogPhase("triage-1", "Support triage", "app-support-triage"),
      ],
    });

    const backlog = within(screen.getByTestId("redesign-console-column-backlog"));
    expect(backlog.getByRole("button", { name: "Toggle Backlog details" })).toBeInTheDocument();
    expect(backlog.getByRole("button", { name: "Toggle Support triage details" })).toBeInTheDocument();
    expect(screen.queryByTestId("backlog-runs-summary")).not.toBeInTheDocument();
  });
});
