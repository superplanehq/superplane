import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { FactoriesFactoryStageRun } from "@/api-client";
import { TooltipProvider } from "@/ui/tooltip";

import type { CreateWithAgentMessage, CreateWithAgentView } from "../createWithAgentTypes";
import { PlanningReview } from "./PlanningReview";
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

function stageBoard(runs: FactoriesFactoryStageRun[]): TaskRunsValue {
  return {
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
}

function chat(runs: FactoriesFactoryStageRun[], view: Partial<CreateWithAgentView> = {}) {
  const value = stageBoard(runs);
  return (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <TooltipProvider>
          <TaskRunsContext.Provider value={value}>
            <WorkOrderIntentDocument
              {...INTENT_DOC}
              artifacts={[]}
              analysis={analysisChat({ view: { ...WAITING_COMPOSER_VIEW, ...view } })}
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

  it("places each run after the message sent before it started", () => {
    const noteAt = Date.now() - 60_000;
    const startedAt = (run: FactoriesFactoryStageRun, offsetMs: number) => ({
      ...run,
      run: { ...run.run, createdAt: new Date(noteAt + offsetMs).toISOString() },
    });
    const olderRun = startedAt(CONTEXT_RUN, -30_000);
    const newerRun = startedAt(taskRun("newer-run", "Refresh support context", "Webhook #7821"), 30_000);
    const note: CreateWithAgentMessage = {
      id: "note",
      kind: "text",
      role: "user",
      text: "Keep the change in the refund dispatcher.",
      createdAtMs: noteAt,
    };

    render(chat([ACKNOWLEDGMENT, olderRun, newerRun], { messages: [note] }));

    const noteBubble = screen.getByText(note.text);
    const position = (testId: string) => noteBubble.compareDocumentPosition(screen.getByTestId(testId));
    expect(position("task-run-row-context-run") & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy();
    expect(position("task-run-row-newer-run") & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("pins the survey below the chat log and keeps the Skip option", () => {
    render(
      chat([ACKNOWLEDGMENT], {
        messages: [{ id: "question", kind: "text", role: "agent", text: "Two questions first." }],
        survey: {
          id: "survey-1",
          questions: [{ prompt: "Where should the deduplication key come from?", options: ["The original attempt"] }],
        },
      }),
    );

    const survey = screen.getByTestId("create-with-agent-survey");
    expect(screen.getByTestId("split-run-intent-chat-log")).not.toContainElement(survey);
    expect(within(survey).getByRole("button", { name: /Skip/ })).toBeInTheDocument();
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

  it("shows the confidence score as squares and opens the checks with status glyphs", async () => {
    const user = userEvent.setup();
    const metric = (name: string, score: number) => ({
      id: name,
      key: name.toLowerCase(),
      name,
      score,
      maxScore: 3,
      level: score >= 3 ? ("positive" as const) : ("caution" as const),
      summary: `${name} summary.`,
    });
    render(
      <TaskRunsContext.Provider value={stageBoard([])}>
        <TooltipProvider>
          <PlanningReview
            open={false}
            title="Refund retry deduplication"
            confidence={{ score: 2, maxScore: 3, summary: "One check needs review." }}
            reviewMetrics={[metric("Clarity", 3), metric("Complexity", 2), metric("Verifiability", 3)]}
            questionsPending
          />
        </TooltipProvider>
      </TaskRunsContext.Provider>,
    );

    const confidence = screen.getByTestId("split-run-intent-composer-confidence");
    const squares = within(confidence).getByTestId("split-run-intent-composer-confidence-meter").children;
    expect([...squares].map((square) => (square as HTMLElement).dataset.filled)).toEqual(["true", "true", "false"]);
    expect(screen.queryByTestId("split-run-intent-review-metrics")).not.toBeInTheDocument();

    await user.click(confidence);

    const checks = screen.getByTestId("split-run-intent-review-metrics");
    expect(within(checks).getAllByRole("img")).toHaveLength(3);
  });

  it("keeps checks that need review collapsed until the user opens them", async () => {
    const user = userEvent.setup();
    const metric = (name: string, score: number) => ({
      id: name,
      key: name.toLowerCase(),
      name,
      score,
      maxScore: 3,
      level: score >= 3 ? ("positive" as const) : ("caution" as const),
      summary: `${name} summary.`,
    });
    render(
      <TaskRunsContext.Provider value={stageBoard([])}>
        <TooltipProvider>
          <PlanningReview
            open={false}
            title="Refund retry deduplication"
            confidence={{ score: 2, maxScore: 3, summary: "One check needs review." }}
            reviewMetrics={[metric("Clarity", 3), metric("Complexity", 2), metric("Verifiability", 3)]}
          />
        </TooltipProvider>
      </TaskRunsContext.Provider>,
    );

    const confidence = screen.getByTestId("split-run-intent-composer-confidence");
    expect(confidence).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByTestId("split-run-intent-review-metrics")).not.toBeInTheDocument();

    await user.click(confidence);

    expect(confidence).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("split-run-intent-review-metrics")).toBeVisible();
  });
});
