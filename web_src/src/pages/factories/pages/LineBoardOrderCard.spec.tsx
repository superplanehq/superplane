import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "bun:test";
import { MemoryRouter } from "react-router";
import userEvent from "@testing-library/user-event";

import type { FactoriesWorkOrderSummary } from "@/api-client";

import { FactoriesLayoutContext, type FactoriesLayoutContextValue } from "../layout/factoriesLayoutContext";
import type { WorkOrderCardContext } from "../workOrders/WorkOrderCard";
import { LineBoardOrderCard } from "./LineBoardOrderCard";
import { LineBoardAutomationContext } from "./lineBoardAutomationContext";
import { BOARD_IMPLEMENT_NOTIFY_ORDER } from "../__fixtures__/lineMetricsBoardOrders";
import type { ManualCustomAutomation } from "../lib/customAutomation";

const layout: FactoriesLayoutContextValue = {
  organizationId: "org-1",
  factoryId: "factory-1",
  factoryKey: "RF",
  factory: { id: "factory-1", name: "Refunds", key: "RF" },
  factories: [],
  openCreateWorkOrder: () => undefined,
};

const cardContext: WorkOrderCardContext = {
  organizationId: "org-1",
  factoryId: "factory-1",
  factoryKey: "RF",
  canDispatch: true,
  canAssign: true,
  dispatchingOrderIds: new Set(),
  isAssigneesSaving: false,
  onDispatch: vi.fn().mockResolvedValue(undefined),
  onAssigneesSave: vi.fn().mockResolvedValue(undefined),
};

const draft: FactoriesWorkOrderSummary = {
  id: "wo-1",
  number: "1",
  title: "The site feels weird lately",
  state: "STATE_DRAFT",
  createdAt: "2026-08-28T10:00:00Z",
  updatedAt: "2026-08-28T10:00:00Z",
  lineDispatches: [],
  assignees: [],
};

function renderCard(
  order: FactoriesWorkOrderSummary = draft,
  options: {
    isAnalyzing?: boolean;
    creditLabel?: string;
    showMergeConfidence?: boolean;
    automations?: ManualCustomAutomation[];
    canUpdate?: boolean;
  } = {},
) {
  const onOpenWorkOrder = vi.fn();
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const card = (currentOrder: FactoriesWorkOrderSummary) => (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <FactoriesLayoutContext.Provider value={layout}>
          <LineBoardAutomationContext.Provider
            value={{ automations: options.automations ?? [], canUpdate: options.canUpdate ?? false }}
          >
            <LineBoardOrderCard
              order={currentOrder}
              workOrderCardContext={cardContext}
              onOpenWorkOrder={onOpenWorkOrder}
              isAnalyzing={options.isAnalyzing}
              creditLabel={options.creditLabel}
              showMergeConfidence={options.showMergeConfidence}
            />
          </LineBoardAutomationContext.Provider>
        </FactoriesLayoutContext.Provider>
      </MemoryRouter>
    </QueryClientProvider>
  );
  const view = render(card(order));
  return { onOpenWorkOrder, rerenderOrder: (nextOrder: FactoriesWorkOrderSummary) => view.rerender(card(nextOrder)) };
}

function planningSessionRequests(fetchMock: ReturnType<typeof vi.spyOn>): string[] {
  const urls: string[] = [];
  for (const call of fetchMock.mock.calls) {
    const url = String(call[0]);
    if (url.includes("/planning-session")) {
      urls.push(url);
    }
  }
  return urls;
}

describe("LineBoardOrderCard", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it.each([false, true])(
    "offers individually selectable required work only with update permission: %s",
    async (canUpdate) => {
      const dispatch = BOARD_IMPLEMENT_NOTIFY_ORDER.lineDispatches![0];
      const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(
        async () =>
          new Response(JSON.stringify({ runId: "manual-run" }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          }),
      );
      const order = {
        ...BOARD_IMPLEMENT_NOTIFY_ORDER,
        id: "board-manual-task",
        lineDispatches: [
          {
            ...dispatch,
            currentStageKey: "custom-qa",
            steps: [
              { appId: "qa", stageKey: "custom-qa", manualStart: true },
              { appId: "docs", stageKey: "custom-qa", manualStart: true },
              { appId: "async", stageKey: "custom-qa" },
            ],
            stepExecutions: [
              {
                ...dispatch.stepExecutions![0],
                stepIndex: 2,
                stageKey: "custom-qa",
                state: "STATE_STARTED" as const,
                run: { id: "async-run", appId: "async" },
              },
            ],
          },
        ],
      };
      const { onOpenWorkOrder } = renderCard(order, {
        canUpdate,
        automations: [
          { id: "qa", name: "Review task", columnKey: "custom-qa" },
          { id: "docs", name: "Update Docs", columnKey: "custom-qa" },
        ],
      });
      if (!canUpdate) {
        expect(screen.queryByRole("button", { name: "Run automation" })).toBeNull();
        return;
      }
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", { name: "Run automation" }));
      await user.click(screen.getByRole("menuitem", { name: "Update Docs" }));
      expect(await screen.findByRole("status")).toHaveTextContent("Update Docs started.");
      const startRequest = fetchMock.mock.calls.find(([request]) =>
        (request instanceof Request ? request.url : String(request)).includes("/custom-automations/docs:run"),
      );
      expect(startRequest).toBeDefined();
      const request = startRequest![0];
      expect(
        request instanceof Request ? await request.clone().json() : JSON.parse(String(startRequest![1]?.body)),
      ).toEqual({ workOrderId: "board-manual-task" });
      expect(onOpenWorkOrder).not.toHaveBeenCalled();
      await user.click(screen.getByRole("button", { name: `Open ${order.title}` }));
      expect(onOpenWorkOrder).toHaveBeenCalledWith(order.id, order);
    },
  );

  it("does not load a planning session for a draft on the board", () => {
    const fetchMock = vi.spyOn(globalThis, "fetch");
    renderCard();

    expect(planningSessionRequests(fetchMock)).toEqual([]);
    expect(screen.queryByTestId("work-order-card-analyzing-wo-1")).not.toBeInTheDocument();
  });

  it("shows No credit when backlog analysis stopped for hosted credit", () => {
    renderCard(draft, { creditLabel: "No credit" });

    expect(screen.getByText("No credit")).toBeInTheDocument();
  });

  it("hides the analysis credit label after the task leaves the backlog", () => {
    renderCard({ ...draft, state: "STATE_CLOSED", result: "RESULT_COMPLETED" }, { creditLabel: "No credit" });

    expect(screen.queryByText("No credit")).not.toBeInTheDocument();
  });

  it("shows a local backlog analysis without loading a planning session", () => {
    const fetchMock = vi.spyOn(globalThis, "fetch");
    renderCard(draft, { isAnalyzing: true });

    expect(screen.getByTestId("work-order-card-analyzing-wo-1")).toBeInTheDocument();
    expect(planningSessionRequests(fetchMock)).toEqual([]);
  });

  it("shows that the agent is working from the planning session summary", () => {
    const fetchMock = vi.spyOn(globalThis, "fetch");
    renderCard({
      ...draft,
      planningSession: { id: "ps-1", state: "running", executionId: "exec-1", runnerState: "running" },
      checkScores: [{ key: "confidence", name: "Confidence score", score: 4, maxScore: 5 }],
    });

    expect(screen.getByTestId("work-order-card-analyzing-wo-1")).toBeInTheDocument();
    expect(screen.getByText("Planning")).toBeVisible();
    expect(planningSessionRequests(fetchMock)).toEqual([]);
  });

  it("shows queued planning at the limit and switches to Planning when the runner starts", () => {
    const queuedOrder: FactoriesWorkOrderSummary = {
      ...draft,
      planningSession: {
        id: "ps-1",
        state: "running",
        executionId: "exec-1",
        runnerState: "pending",
        blockedByParallelismLimit: true,
      },
    };
    const view = renderCard(queuedOrder, { isAnalyzing: true });

    expect(screen.getByText("Queued for planning")).toBeVisible();
    expect(screen.getByText("Parallelism limit reached.")).toBeVisible();
    expect(screen.getByText("Starts automatically when a slot is free.")).toBeVisible();
    expect(screen.queryByTestId("work-order-card-analyzing-wo-1")).not.toBeInTheDocument();

    view.rerenderOrder({
      ...queuedOrder,
      planningSession: { ...queuedOrder.planningSession, runnerState: "running", blockedByParallelismLimit: false },
    });

    expect(screen.getByText("Planning")).toBeVisible();
    expect(screen.queryByText("Queued for planning")).not.toBeInTheDocument();
    expect(screen.queryByText("Parallelism limit reached.")).not.toBeInTheDocument();
    expect(screen.getByTestId("work-order-card-analyzing-wo-1")).toBeInTheDocument();
  });

  it("shows a generic wait for queued planning without a parallelism reason", () => {
    renderCard({
      ...draft,
      planningSession: {
        id: "ps-1",
        state: "running",
        executionId: "exec-1",
        runnerState: "queued",
      },
    });

    expect(screen.getByText("Queued for planning")).toBeVisible();
    expect(screen.getByText("Starts automatically when a runner is available.")).toBeVisible();
    expect(screen.queryByText("Parallelism limit reached.")).not.toBeInTheDocument();
    expect(screen.queryByTestId("work-order-card-analyzing-wo-1")).not.toBeInTheDocument();
  });

  it("shows an agent question from the planning session summary", () => {
    const fetchMock = vi.spyOn(globalThis, "fetch");
    renderCard({
      ...draft,
      planningSession: {
        id: "ps-1",
        state: "running",
        waitState: "pending",
        executionId: "exec-1",
        runnerState: "running",
        survey: { id: "survey-1", questions: [{ prompt: "Which API?", options: ["REST"] }] },
      },
    });

    expect(screen.getByTestId("work-order-card-agent-question-wo-1")).toBeInTheDocument();
    expect(screen.queryByTestId("work-order-card-analyzing-wo-1")).not.toBeInTheDocument();
    expect(screen.queryByText("Planning")).not.toBeInTheDocument();
    expect(planningSessionRequests(fetchMock)).toEqual([]);
  });

  it("hides a stale queued runner after the planning session ends", () => {
    renderCard({
      ...draft,
      planningSession: {
        id: "ps-1",
        state: "ended",
        executionId: "exec-1",
        runnerState: "pending",
        blockedByParallelismLimit: true,
      },
    });

    expect(screen.queryByText("Queued for planning")).not.toBeInTheDocument();
    expect(screen.queryByText("Parallelism limit reached.")).not.toBeInTheDocument();
    expect(screen.queryByTestId("work-order-card-analyzing-wo-1")).not.toBeInTheDocument();
  });

  it("shows merge confidence on a verify card with the Confidence prefix", () => {
    renderCard({
      ...draft,
      id: "wo-verify",
      state: "STATE_OPEN",
      title: "Ship refund retries",
      checkScores: [
        { key: "risk-review", name: "Blast radius", score: 1, maxScore: 5 },
        { key: "drift-review", name: "Drift", score: 1, maxScore: 5 },
        { key: "code-coverage", name: "Code quality", score: 80, maxScore: 100 },
      ],
    });

    const chip = screen.getByRole("img", {
      name: "Merge confidence. Correctness: Passed. Blast radius: Passed",
    });
    expect(chip).toHaveTextContent("Confidence");
    expect(chip).not.toHaveTextContent(/\d/);
    expect(screen.queryByText("Blast radius")).not.toBeInTheDocument();
    expect(screen.getByTestId("work-order-card-merge-wo-verify-meter").children).toHaveLength(2);
  });

  it("orders the available merge checks and reports each result", () => {
    renderCard({
      ...draft,
      id: "wo-verify",
      state: "STATE_OPEN",
      checkScores: [
        { key: "performance-review", name: "Performance", score: 5, maxScore: 5 },
        { key: "risk-review", name: "Blast radius", score: 3, maxScore: 5 },
      ],
    });

    expect(
      screen.getByRole("img", { name: "Merge confidence. Performance: Passed. Blast radius: Needs review" }),
    ).not.toHaveTextContent("Merge");
  });

  it("hides the merge chip when no merge confidence check exists", () => {
    renderCard({
      ...draft,
      id: "wo-open",
      state: "STATE_OPEN",
      checkScores: [{ key: "code-coverage", name: "Code quality", score: 80, maxScore: 100 }],
    });

    expect(screen.queryByRole("img", { name: /Merge confidence/ })).not.toBeInTheDocument();
  });

  it("hides merge confidence on a done card", () => {
    renderCard(
      {
        ...draft,
        id: "wo-done",
        state: "STATE_CLOSED",
        result: "RESULT_COMPLETED",
        checkScores: [{ key: "security-review", name: "Security", score: 4, maxScore: 5 }],
      },
      { showMergeConfidence: false },
    );

    expect(screen.getByText("The site feels weird lately")).toBeInTheDocument();
    expect(screen.queryByRole("img", { name: /Merge confidence/ })).not.toBeInTheDocument();
  });

  it("shows Clarity and Confidence only on a draft", () => {
    render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <MemoryRouter>
          <FactoriesLayoutContext.Provider
            value={{
              ...layout,
              factory: {
                id: "factory-1",
                name: "Refunds",
                key: "RF",
                planning: { enabled: true, clarity: true, confidence: true },
              },
            }}
          >
            <LineBoardOrderCard
              order={{
                ...draft,
                checkScores: [
                  { key: "clarity", name: "Clarity score", score: 5, maxScore: 5 },
                  { key: "confidence", name: "Confidence score", score: 3, maxScore: 5 },
                ],
              }}
              workOrderCardContext={cardContext}
              onOpenWorkOrder={vi.fn()}
            />
          </FactoriesLayoutContext.Provider>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    expect(screen.getByText("Clarity")).toBeInTheDocument();
    expect(screen.getByText("Confidence")).toBeInTheDocument();
    expect(screen.queryByRole("img", { name: /Merge confidence/ })).not.toBeInTheDocument();
  });

  it("keeps merge confidence when planning hides Clarity and Confidence", () => {
    render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <MemoryRouter>
          <FactoriesLayoutContext.Provider
            value={{
              ...layout,
              factory: {
                id: "factory-1",
                name: "Refunds",
                key: "RF",
                planning: { enabled: true, clarity: false, confidence: false },
              },
            }}
          >
            <LineBoardOrderCard
              order={{
                ...draft,
                id: "wo-hidden-planning",
                checkScores: [
                  { key: "clarity", name: "Clarity score", score: 5, maxScore: 5 },
                  { key: "confidence", name: "Confidence score", score: 2, maxScore: 5 },
                  { key: "reversibility-review", name: "Reversibility", score: 4, maxScore: 5 },
                ],
              }}
              workOrderCardContext={cardContext}
              onOpenWorkOrder={vi.fn()}
            />
          </FactoriesLayoutContext.Provider>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    expect(screen.getByRole("img", { name: "Merge confidence. Reversibility: Passed" })).toHaveTextContent(
      "Confidence",
    );
    expect(screen.queryByText("Clarity")).not.toBeInTheDocument();
    expect(screen.queryByTestId("work-order-card-score-wo-hidden-planning")).not.toBeInTheDocument();
  });
});
