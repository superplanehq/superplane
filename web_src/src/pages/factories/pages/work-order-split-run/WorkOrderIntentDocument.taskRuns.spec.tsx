import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { FactoriesFactoryStageRun } from "@/api-client";
import { TooltipProvider } from "@/ui/tooltip";

import { TaskRunsContext, type TaskRunsValue } from "./taskRuns/taskRunsContext";
import { WorkOrderIntentDocument } from "./WorkOrderIntentDocument";
import {
  analysisChat,
  INTENT_DOC,
  IntentDocumentResizeObserver,
  WAITING_COMPOSER_VIEW,
} from "./WorkOrderIntentDocument.testHelpers";
import { resetStreamMemoryForTests } from "./useStreamOnUpdate";

function taskRun(id: string, automationName: string, customName: string, status = "completed") {
  return {
    stageKey: "backlog",
    automationName,
    trigger: "Webhook",
    status,
    run: { id, canvasId: `${id}-app`, rootEvent: { id: `${id}-event`, nodeId: "on-webhook", customName } },
  } satisfies FactoriesFactoryStageRun;
}

const ACKNOWLEDGMENT = {
  ...taskRun("comment-run", "Comment on GitHub issue", "Issue #12"),
  githubCommentUrl: "https://github.com/acme/payments/issues/12#issuecomment-1",
  githubCommentAt: new Date().toISOString(),
};
const CONTEXT_RUN = taskRun("context-run", "Refresh support context", "Webhook #7820");

const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });

function chat(runs: FactoriesFactoryStageRun[]) {
  const value: TaskRunsValue = {
    organizationId: "org-1",
    factoryId: "factory-1",
    runs,
    acknowledgment: ACKNOWLEDGMENT,
    loadFailed: false,
    refreshing: false,
    canRetry: true,
    openRun: vi.fn(),
    runDetailsHref: () => undefined,
    refresh: async () => {},
  };
  return (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <TooltipProvider>
          <TaskRunsContext.Provider value={value}>
            <WorkOrderIntentDocument
              {...INTENT_DOC}
              artifacts={[]}
              analysis={analysisChat({ view: WAITING_COMPOSER_VIEW })}
            />
          </TaskRunsContext.Provider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

describe("WorkOrderIntentDocument task runs", () => {
  beforeEach(() => {
    vi.stubGlobal("ResizeObserver", IntentDocumentResizeObserver);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    resetStreamMemoryForTests();
  });

  it("shows the GitHub acknowledgment once and lists the other runs in the chat", () => {
    render(chat([ACKNOWLEDGMENT, CONTEXT_RUN]));

    const acknowledgment = screen.getByTestId("task-run-acknowledgment");
    expect(within(acknowledgment).getByRole("link", { name: /View comment/ })).toHaveAttribute(
      "href",
      ACKNOWLEDGMENT.githubCommentUrl,
    );
    const rows = within(screen.getByTestId("task-runs-chat")).getAllByRole("button");
    expect(rows.map((row) => row.dataset.testid)).toEqual(["task-run-row-context-run"]);
  });

  it("keeps the composer focus and draft when a new run arrives", async () => {
    const user = userEvent.setup();
    const view = render(chat([ACKNOWLEDGMENT, CONTEXT_RUN]));
    const composer = screen.getByTestId("split-run-intent-composer");
    await user.click(composer);

    view.rerender(
      chat([ACKNOWLEDGMENT, CONTEXT_RUN, taskRun("next-run", "Refresh support context", "Webhook #7821", "running")]),
    );

    expect(screen.getByTestId("task-run-row-next-run")).toBeInTheDocument();
    expect(screen.getByTestId("split-run-intent-composer")).toBe(composer);
    expect(composer).toHaveFocus();
  });
});
