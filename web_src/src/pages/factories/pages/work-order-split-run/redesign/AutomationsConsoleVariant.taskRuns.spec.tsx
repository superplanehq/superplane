import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "bun:test";

import type { FactoriesFactoryStageRun } from "@/api-client";
import { ThemeProvider } from "@/contexts/ThemeProvider";
import { TooltipProvider } from "@/ui/tooltip";

import { TWO_HOURS_AGO } from "../../../__fixtures__/factoryPageIds";
import { LiveHeaderSpendProvider } from "../liveHeaderSpendContext";
import { SPLIT_RUN_RUNNING } from "../splitRunMocks";
import { TaskRunsContext, type TaskRunsValue } from "../taskRuns/taskRunsContext";
import { AutomationsConsoleVariant } from "./AutomationsConsoleVariant";

function taskRun(id: string, stageKey: string, automationName: string, customName: string, minutesAgo: number) {
  return {
    stageKey,
    automationName,
    trigger: "Webhook",
    status: "completed",
    run: {
      id,
      canvasId: `${id}-app`,
      createdAt: new Date(Date.now() - minutesAgo * 60_000).toISOString(),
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
  render(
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
}

describe("AutomationsConsoleVariant task runs", () => {
  it("collapses Backlog into one row after the task leaves Backlog", async () => {
    const user = userEvent.setup();
    renderConsole([
      taskRun("comment-run", "backlog", "Comment on GitHub issue", "Issue #12", 90),
      taskRun("context-run", "backlog", "Refresh support context", "Webhook #7820", 80),
    ]);

    const summary = screen.getByTestId("backlog-runs-summary");
    expect(summary).toHaveAttribute("aria-expanded", "false");
    expect(summary).toHaveTextContent("Comment on GitHub issue");
    expect(screen.queryByTestId("task-run-row-context-run")).not.toBeInTheDocument();

    await user.click(summary);

    expect(summary).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("task-run-row-comment-run")).toBeVisible();
    expect(screen.getByTestId("task-run-row-context-run")).toBeVisible();
  });

  it("shows one row for each delivery of the same automation under its stage", () => {
    renderConsole([
      taskRun("ticket-814", "phase-0", "Sync support ticket", "Ticket 814", 20),
      taskRun("ticket-815", "phase-0", "Sync support ticket", "Ticket 815", 10),
    ]);

    const rows = within(screen.getByTestId("task-runs-timeline")).getAllByRole("button");
    expect(rows.map((row) => row.dataset.testid)).toEqual(["task-run-row-ticket-814", "task-run-row-ticket-815"]);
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
