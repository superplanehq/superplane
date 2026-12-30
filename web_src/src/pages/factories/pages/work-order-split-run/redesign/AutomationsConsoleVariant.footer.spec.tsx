import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, spyOn, mock } from "bun:test";
import * as toast from "@/lib/toast";
import { factoryQueryKeys } from "@/hooks/useFactoryData";
import type { FactoriesFactoryPullRequestActivity } from "@/api-client";
import { ThemeProvider } from "@/contexts/ThemeProvider";
import { TooltipProvider } from "@/ui/tooltip";
import { planLineDispatch, planLineExecution } from "../../../__fixtures__/factoryPagePlanLine";
import { OPEN_WORK_ORDER } from "../../../__fixtures__/factoryPageResponses";
import { formatWorkOrderDateTime } from "../../../lib/workOrderDateTime";
import { prFeedbackLogRunsFromPullRequests } from "../../useWorkOrderPRFeedbackRunHref";
import { LiveHeaderSpendProvider, useReportLiveHeaderSpend } from "../liveHeaderSpendContext";
import { SPLIT_RUN_RUNNING, splitRunFixtureForWorkOrder } from "../splitRunMocks";
import { AutomationsConsoleVariant } from "./AutomationsConsoleVariant";
import { renderConsole } from "./consoleTestSupport";

function feedbackFooterFixture(activities: FactoriesFactoryPullRequestActivity[]) {
  return splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, {
    demoArtifacts: false,
    prFeedbackRuns: prFeedbackLogRunsFromPullRequests(
      [{ number: "12", activities }],
      [{ canvasId: "checks-app", name: "Fix pull request checks" }],
    ),
  });
}

function feedbackActivity(
  id: string,
  minutesAgo: number,
  usage: Partial<FactoriesFactoryPullRequestActivity> = {},
): FactoriesFactoryPullRequestActivity {
  return {
    title: "Fix failing checks",
    run: {
      id,
      canvasId: "checks-app",
      state: "STATE_FINISHED",
      result: "RESULT_PASSED",
      createdAt: new Date(Date.now() - minutesAgo * 60_000).toISOString(),
    },
    ...usage,
  };
}

function openChecksCard() {
  const toggle = screen.getByRole("button", { name: "Toggle Fix pull request checks details" });
  if (toggle.getAttribute("aria-expanded") !== "true") fireEvent.click(toggle);
}

function showRunDetails() {
  fireEvent.click(screen.getByRole("button", { name: "Show run details" }));
}

describe("AutomationsConsoleVariant run footer", () => {
  it("expands the review card for a linked earlier run and lets the reader close it", () => {
    const fixture = feedbackFooterFixture([
      feedbackActivity("earlier", 8, { title: "Earlier checks" }),
      feedbackActivity("latest", 2),
    ]);
    const view = renderConsole(fixture, {}, undefined, "/org-1/workspaces/sp/task/8?reviewRun=earlier");
    const toggle = screen.getByRole("button", { name: "Toggle Fix pull request checks details" });
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("button", { name: "Toggle Earlier checks", expanded: true })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Toggle Fix failing checks", expanded: false })).toBeInTheDocument();
    fireEvent.click(toggle);
    view.rerenderConsole({ ...fixture });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
  });

  it("shows Grok Build spend and tokens without a separate run history in the task summary", () => {
    const execution = planLineExecution("implement", {
      executedModels: ["composer"],
      usageMeasured: true,
      totalTokens: "1500000",
      costCents: "3",
    });
    const dispatch = planLineDispatch([execution], {
      steps: [{ name: "Implement", stepIndex: 0, provider: "cursor", requestedModels: ["default"] }],
    });
    renderConsole(
      splitRunFixtureForWorkOrder(
        { ...OPEN_WORK_ORDER, lineDispatches: [dispatch], totalTokens: execution.totalTokens, totalCostCents: "3" },
        { demoArtifacts: false },
      ),
    );

    const summary = screen.getByTestId("redesign-console-context");
    expect(summary).toHaveTextContent("$0.03 · 1.5M tokens");
    expect(within(summary).queryByRole("region", { name: "Grok Build subscription" })).not.toBeInTheDocument();
  });

  it("restarts a failed pull request run without agent steps and recovers from a request error", async () => {
    const now = Date.now();
    const failed = feedbackActivity("failed", 1, {
      run: {
        id: "failed",
        canvasId: "checks-app",
        state: "STATE_FINISHED",
        result: "RESULT_FAILED",
        createdAt: new Date(now - 120_000).toISOString(),
      },
    });
    const fixture = feedbackFooterFixture([failed]);
    expect(fixture.phases.find((phase) => phase.runId === "failed")?.stepIndex).toBeUndefined();
    const originalFetch = globalThis.fetch.bind(globalThis);
    const requests: Request[] = [];
    const attemptEvents = new Map<string, string>();
    let finishRestart: (response: Response) => void = () => {};
    const fetchSpy = spyOn(globalThis, "fetch").mockImplementation(
      async (input: RequestInfo | URL, init?: RequestInit) => {
        const request = input instanceof Request ? input : new Request(input, init);
        const path = new URL(request.url).pathname;
        if (path === "/api/v1/canvases/checks-app/runs/failed") {
          return Response.json({ run: { ...failed.run, rootEvent: { id: "root-event", nodeId: "root-trigger" } } });
        }
        const runId = path.split("/").at(-1) ?? "";
        if (attemptEvents.has(runId)) {
          return Response.json({
            run: {
              id: runId,
              canvasId: "checks-app",
              state: "STATE_FINISHED",
              result: "RESULT_FAILED",
              rootEvent: { id: attemptEvents.get(runId), nodeId: "root-trigger" },
            },
          });
        }
        if (path.endsWith("/reemit")) {
          requests.push(request);
          return new Promise<Response>((resolve) => {
            finishRestart = resolve;
          });
        }
        return originalFetch(input, init);
      },
    );
    const errorToast = spyOn(toast, "showErrorToast").mockImplementation(() => {});
    const onRerunStep = mock(() => {});
    try {
      const view = renderConsole(fixture, {
        organizationId: "org-1",
        factoryId: "factory-1",
        orderId: "order-1",
        canStopRun: true,
        onRerunStep,
      });
      const invalidate = spyOn(view.client, "invalidateQueries");
      openChecksCard();
      const retry = () => screen.getByRole("button", { name: "Retry" });
      await screen.findByRole("button", { name: "Retry" });
      fireEvent.click(retry());
      await waitFor(() => expect(retry()).toBeDisabled());
      fireEvent.click(retry());
      await waitFor(() => expect(requests).toHaveLength(1));
      expect(new URL(requests[0].url).pathname).toBe(
        "/api/v1/canvases/checks-app/triggers/root-trigger/events/root-event/reemit",
      );
      expect(requests[0].method).toBe("POST");
      expect(requests[0].headers.get("x-organization-id")).toBe("org-1");
      expect(onRerunStep).not.toHaveBeenCalled();
      await act(async () => finishRestart(Response.json({ message: "Restart failed" }, { status: 500 })));
      await waitFor(() => expect(errorToast).toHaveBeenCalled());
      await waitFor(() => expect(retry()).toBeEnabled());
      fireEvent.click(retry());
      await waitFor(() => expect(requests).toHaveLength(2));
      await act(async () => finishRestart(Response.json({ eventId: "new-event" })));
      await waitFor(() => expect(view.client.isFetching({ queryKey: ["canvases", "runs"] })).toBe(0));
      await waitFor(() => expect(retry()).toBeDisabled());
      fireEvent.click(retry());
      expect(requests).toHaveLength(2);
      expect(invalidate).toHaveBeenCalledWith({ queryKey: ["canvases"] });
      expect(invalidate).toHaveBeenCalledWith({
        queryKey: factoryQueryKeys.workOrderDetail("org-1", "factory-1", "order-1"),
      });
      const newAttempt = (id: string) =>
        feedbackActivity(id, 0, {
          run: {
            id,
            canvasId: "checks-app",
            state: "STATE_FINISHED",
            result: "RESULT_FAILED",
            createdAt: new Date(id === "new-run" ? now : now - 60_000).toISOString(),
          },
        });
      attemptEvents.set("unrelated-run", "other-event");
      view.rerenderConsole(feedbackFooterFixture([failed, newAttempt("unrelated-run")]));
      await waitFor(() => expect(view.client.isFetching({ queryKey: ["canvases", "runs"] })).toBe(0));
      expect(retry()).toBeDisabled();
      attemptEvents.set("new-run", "new-event");
      view.rerenderConsole(feedbackFooterFixture([failed, newAttempt("new-run"), newAttempt("unrelated-run")]));
      await waitFor(() => expect(retry()).toBeEnabled());
      fireEvent.click(retry());
      await waitFor(() => expect(requests).toHaveLength(3));
      await act(async () => finishRestart(Response.json({ message: "Restart failed" }, { status: 500 })));
      await waitFor(() => expect(retry()).toBeEnabled());
      view.rerenderConsole(
        feedbackFooterFixture([
          failed,
          feedbackActivity("new-run", 0, { run: { id: "new-run", canvasId: "checks-app", state: "STATE_STARTED" } }),
        ]),
      );
      expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
      showRunDetails();
      expect(
        screen.getAllByRole("button", { name: "Toggle Fix failing checks", expanded: false }).length,
      ).toBeGreaterThan(0);
    } finally {
      fetchSpy.mockRestore();
      errorToast.mockRestore();
    }
  });

  it.each(["read-only", "passed", "active", "queued", "missing-root", "missing-node", "described-active"])(
    "does not offer failed-run Retry for %s",
    async (guard) => {
      const failed = feedbackActivity("failed", 1, {
        run: {
          id: "failed",
          canvasId: "checks-app",
          state: "STATE_FINISHED",
          result: "RESULT_FAILED",
          createdAt: new Date().toISOString(),
        },
      });
      const activities = guard === "passed" ? [feedbackActivity("passed", 0)] : [failed];
      if (guard === "active" || guard === "queued") {
        activities.unshift(
          feedbackActivity("active", 2, {
            run: { ...failed.run, id: "active", state: guard === "queued" ? "STATE_PENDING" : "STATE_STARTED" },
          }),
        );
      }
      const originalFetch = globalThis.fetch.bind(globalThis);
      const describedRequests: Request[] = [];
      const fetchSpy = spyOn(globalThis, "fetch").mockImplementation(
        async (input: RequestInfo | URL, init?: RequestInit) => {
          const request = input instanceof Request ? input : new Request(input, init);
          if (new URL(request.url).pathname === "/api/v1/canvases/checks-app/runs/failed") {
            describedRequests.push(request);
            return Response.json({
              run: {
                ...failed.run,
                state: guard === "described-active" ? "STATE_STARTED" : "STATE_FINISHED",
                rootEvent:
                  guard === "missing-root"
                    ? undefined
                    : { id: "root", nodeId: guard === "missing-node" ? undefined : "trigger" },
              },
            });
          }
          return originalFetch(input, init);
        },
      );
      try {
        const view = renderConsole(feedbackFooterFixture(activities), {
          organizationId: "org-1",
          canStopRun: guard !== "read-only",
        });
        openChecksCard();
        if (guard.startsWith("missing") || guard === "described-active") {
          await waitFor(() => expect(describedRequests).toHaveLength(1));
          await waitFor(() => expect(view.client.isFetching({ queryKey: ["canvases", "runs"] })).toBe(0));
        }
        expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
      } finally {
        fetchSpy.mockRestore();
      }
    },
  );

  it("keeps repair usage after checks pass and excludes other automations", () => {
    const passed = feedbackActivity("passed", 1, { title: "Checks passed" });
    renderConsole(
      feedbackFooterFixture([
        feedbackActivity("repair-1", 3, { costCents: "12.4", totalTokens: "1200", models: ["claude-sonnet-4-6"] }),
        feedbackActivity("repair-2", 2, {
          costCents: "23.4",
          totalTokens: "2300",
          models: ["claude-sonnet-4-6", "gpt-5"],
        }),
        passed,
        feedbackActivity("other", 1, {
          costCents: "900",
          totalTokens: "90000",
          models: ["other-model"],
          run: { ...passed.run, id: "other", canvasId: "other-app" },
        }),
      ]),
    );
    openChecksCard();
    showRunDetails();
    const footer = screen.getByTestId("redesign-console-run-footer-pr-feedback-passed");
    expect(footer).toHaveTextContent("$0.36");
    expect(footer).toHaveTextContent("3.5k");
    expect(footer).toHaveTextContent("sonnet 4-6 · gpt-5");
    expect(footer.textContent?.match(/sonnet 4-6/g)).toHaveLength(1);
    expect(footer).not.toHaveTextContent("other-model");
    expect(footer).toHaveTextContent(formatWorkOrderDateTime(new Date(passed.run?.createdAt ?? "")));
  });

  it.each([
    { recordedCents: "20", recordedTokens: "3000", expectedCost: "$0.55", expectedTokens: "5k" },
    { recordedCents: "50", recordedTokens: "5000", expectedCost: "$0.60", expectedTokens: "6k" },
  ])("adds earlier usage to the larger recorded or live latest values: %j", (usage) => {
    renderConsole(
      feedbackFooterFixture([
        feedbackActivity("earlier", 2, { costCents: "10", totalTokens: "1000" }),
        feedbackActivity("latest", 1, { costCents: usage.recordedCents, totalTokens: usage.recordedTokens }),
      ]),
      {},
      ["pr-feedback-latest:agent", 4000, 45],
    );
    openChecksCard();
    showRunDetails();
    const footer = screen.getByTestId("redesign-console-run-footer-pr-feedback-latest");
    expect(footer).toHaveTextContent(usage.expectedCost);
    expect(footer).toHaveTextContent(usage.expectedTokens);
  });

  it("omits empty usage for a single run", () => {
    renderConsole(feedbackFooterFixture([feedbackActivity("empty", 1)]));
    openChecksCard();
    showRunDetails();
    const footer = screen.getByTestId("redesign-console-run-footer-pr-feedback-empty");
    expect(footer).not.toHaveTextContent("$");
  });

  it("shows recorded spend and model on the open card footer", () => {
    renderConsole({
      ...SPLIT_RUN_RUNNING,
      phases: SPLIT_RUN_RUNNING.phases.map((phase) =>
        phase.id === "implement"
          ? { ...phase, costCents: "45", totalTokens: "2700", startedAt: "2026-09-30T00:59:00.000Z" }
          : phase,
      ),
    });

    showRunDetails();
    const footer = screen.getByTestId("redesign-console-run-footer-implement");
    expect(footer).toHaveTextContent(formatWorkOrderDateTime(new Date("2026-09-30T00:59:00.000Z")));
    expect(footer).not.toHaveTextContent("Started");
    expect(footer).toHaveTextContent("$0.45");
    expect(footer).toHaveTextContent("2.7k");
    expect(footer).toHaveTextContent("sonnet 4-6");
  });

  it("updates the footer spend from live telemetry", () => {
    function ReportLiveSpend() {
      useReportLiveHeaderSpend("implement:agent", 2100, 45);
      return (
        <AutomationsConsoleVariant
          fixture={SPLIT_RUN_RUNNING}
          source={SPLIT_RUN_RUNNING.source}
          organizationId="org-1"
        />
      );
    }

    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <ThemeProvider>
            <TooltipProvider>
              <LiveHeaderSpendProvider>
                <ReportLiveSpend />
              </LiveHeaderSpendProvider>
            </TooltipProvider>
          </ThemeProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    showRunDetails();
    const footer = screen.getByTestId("redesign-console-run-footer-implement");
    expect(footer).toHaveTextContent("$0.45");
    expect(footer).toHaveTextContent("2.1k");
    expect(footer).toHaveTextContent("sonnet 4-6");
  });
});
