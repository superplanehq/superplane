import { renderConsole } from "./consoleTestSupport";
import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "bun:test";

import { DRAFT_WORK_ORDER } from "../../../__fixtures__/factoryPageResponses";
import { CLOSED_FAILED_WORK_ORDER } from "../../../__fixtures__/factoryPageWorkOrders";
import { BOARD_IMPLEMENT_NOTIFY_ORDER } from "../../../__fixtures__/lineMetricsBoardOrders";
import {
  SPLIT_RUN_RUNNING,
  splitRunFixtureForWorkOrder,
  type SplitRunFixture,
  type SplitRunPhase,
} from "../splitRunMocks";

const manualCustomAutomations = [
  { id: "backlog-custom", name: "Inspect task", columnKey: "backlog" as const },
  { id: "verify-custom", name: "Inspect pull request", columnKey: "verify" as const },
  { id: "done-custom", name: "Close the books", columnKey: "done" as const },
];

describe("AutomationsConsoleVariant manual actions", () => {
  it.each(["STATE_STARTED", "STATE_FINISHED"] as const)(
    "keeps unstarted required work available beside an attached asynchronous run: %s",
    (state) => {
      const dispatch = BOARD_IMPLEMENT_NOTIFY_ORDER.lineDispatches![0];
      const execution = dispatch.stepExecutions![0];
      const fixture = splitRunFixtureForWorkOrder(
        {
          ...BOARD_IMPLEMENT_NOTIFY_ORDER,
          id: "task-with-attached-run",
          lineDispatches: [
            {
              ...dispatch,
              currentStageKey: "custom-qa",
              steps: [
                { appId: "qa-manual", name: "QA", stageKey: "custom-qa", manualStart: true },
                { appId: "async-app", name: "Async", stageKey: "custom-qa" },
              ],
              stepExecutions: [
                {
                  ...execution,
                  state: "STATE_STARTED",
                  stepIndex: 1,
                  stageKey: "custom-qa",
                  run: { id: "async-run", appId: "async-app" },
                },
              ],
            },
          ],
          attachedRuns: [
            {
              ...execution,
              id: "attached",
              stageKey: "custom-qa",
              state,
              result: state === "STATE_FINISHED" ? "RESULT_PASSED" : undefined,
              run: { id: "webhook-run", appId: "qa-manual", appName: "Update Docs" },
            },
          ],
        },
        { demoArtifacts: false, lineStages: [{ key: "custom-qa", name: "QA", kind: "STAGE_KIND_PHASE" }] },
      );
      renderConsole(fixture, {
        organizationId: "org-1",
        factoryId: "factory-1",
        orderId: "task-with-attached-run",
        canStopRun: true,
        manualCustomAutomations: [{ id: "qa-manual", name: "Update Docs", columnKey: "custom-qa" }],
      });
      expect(
        within(screen.getByTestId("redesign-console-column-custom-qa")).getByRole("button", { name: "Run" }),
      ).toBeEnabled();
    },
  );

  it.each([undefined, "RESULT_PASSED", "RESULT_FAILED", "RESULT_CANCELLED", "active", "queued"] as const)(
    "uses the current dispatch after a manual-stage restart: %s",
    (currentResult) => {
      const previous = BOARD_IMPLEMENT_NOTIFY_ORDER.lineDispatches![0];
      const execution = {
        ...previous.stepExecutions![0],
        stageKey: "custom-qa",
        step: "QA",
        run: { id: "old-run", appId: "qa-manual", appName: "Update Docs" },
      };
      const fixture = splitRunFixtureForWorkOrder(
        {
          ...BOARD_IMPLEMENT_NOTIFY_ORDER,
          id: "restarted-manual-task",
          lineDispatches: [
            { ...previous, id: "old-dispatch", state: "STATE_FINISHED", stepExecutions: [execution] },
            {
              ...previous,
              id: "current-dispatch",
              currentStageKey: "custom-qa",
              steps: [{ appId: "qa-manual", name: "QA", stageKey: "custom-qa", manualStart: true }],
              queueItem: currentResult === "queued" ? { appId: "qa-manual", stepIndex: 0 } : undefined,
              stepExecutions:
                currentResult && currentResult !== "queued"
                  ? [
                      {
                        ...execution,
                        id: "current-execution",
                        state: currentResult === "active" ? "STATE_STARTED" : "STATE_FINISHED",
                        result: currentResult === "active" ? undefined : currentResult,
                        run: { ...execution.run, id: "current-run" },
                      },
                    ]
                  : [],
            },
          ],
        },
        {
          demoArtifacts: false,
          lineStages: [{ key: "custom-qa", name: "QA", kind: "STAGE_KIND_PHASE" }],
        },
      );
      renderConsole(fixture, {
        organizationId: "org-1",
        factoryId: "factory-1",
        orderId: "restarted-manual-task",
        canStopRun: true,
        manualCustomAutomations: [{ id: "qa-manual", name: "Update Docs", columnKey: "custom-qa" }],
      });

      const action = within(screen.getByTestId("redesign-console-column-custom-qa")).queryByRole("button", {
        name: /Run/,
      });
      if (currentResult === "RESULT_PASSED" || currentResult === "active" || currentResult === "queued")
        expect(action).toBeNull();
      else expect(action).toBeEnabled();
    },
  );

  it.each([
    { columnKey: "implement", pullRequestState: "STATE_OPEN", eligible: true },
    { columnKey: "verify", pullRequestState: "STATE_OPEN", eligible: true },
    { columnKey: "verify", pullRequestState: "STATE_CLOSED", eligible: false },
  ] as const)(
    "uses current dispatch admission without borrowing history: %j",
    ({ columnKey, pullRequestState, eligible }) => {
      const dispatch = BOARD_IMPLEMENT_NOTIFY_ORDER.lineDispatches![0];
      const fixture = splitRunFixtureForWorkOrder(
        {
          ...BOARD_IMPLEMENT_NOTIFY_ORDER,
          id: "task-current-admission",
          lineDispatches: [
            dispatch,
            {
              ...dispatch,
              id: "current",
              currentStageKey: columnKey,
              state: columnKey === "verify" ? "STATE_FINISHED" : "STATE_ACTIVE",
              result: columnKey === "verify" ? "RESULT_PASSED" : undefined,
              stepExecutions:
                columnKey === "verify"
                  ? []
                  : [{ ...dispatch.stepExecutions![0], state: "STATE_STARTED", result: undefined }],
            },
          ],
          pullRequests: [{ id: "pr", state: pullRequestState, url: "https://github.com/acme/app/pull/1" }],
        },
        { demoArtifacts: false },
      );
      renderConsole(fixture, {
        organizationId: "org-1",
        factoryId: "factory-1",
        orderId: "task-current-admission",
        canStopRun: true,
        manualCustomAutomations: [{ id: "manual", name: "Inspect task", columnKey }],
      });
      const action = within(screen.getByTestId(`redesign-console-column-${columnKey}`)).queryByRole("button", {
        name: "Run",
      });
      if (eligible) expect(action).toBeEnabled();
      else expect(action).toBeNull();
    },
  );

  it.each(["custom-qa", "phase-0"])(
    "offers unstarted custom work only in its matching stage: %s",
    (currentStageKey) => {
      const fixture = splitRunFixtureForWorkOrder(
        {
          ...BOARD_IMPLEMENT_NOTIFY_ORDER,
          lineDispatches: BOARD_IMPLEMENT_NOTIFY_ORDER.lineDispatches?.map((dispatch) => ({
            ...dispatch,
            currentStageKey,
            steps: [{ appId: "qa-manual", stageKey: "custom-qa", manualStart: true }],
            stepExecutions: [],
          })),
        },
        { demoArtifacts: false },
      );
      fixture.stageColumns = [{ id: "custom-qa", title: "QA" }, ...(fixture.stageColumns ?? [])];
      renderConsole(fixture, {
        organizationId: "org-1",
        factoryId: "factory-1",
        orderId: BOARD_IMPLEMENT_NOTIFY_ORDER.id,
        canStopRun: true,
        manualCustomAutomations: [{ id: "qa-manual", name: "Update Docs", columnKey: "custom-qa" }],
      });
      const action = within(screen.getByTestId("redesign-console-column-custom-qa")).queryByRole("button", {
        name: /Run/,
      });
      if (currentStageKey === "custom-qa") expect(action).toBeEnabled();
      else expect(action).toBeNull();
    },
  );

  it.each([
    { scenario: "no matching run", eligible: true },
    { scenario: "different current stage", currentStageKey: "implement", eligible: false },
    { scenario: "app not listed for manual start", manualStageAppIds: [], eligible: false },
    { scenario: "app queued", queuedStageAppId: "qa-manual", eligible: false },
    { scenario: "another app queued", queuedStageAppId: "other-app", eligible: true },
    { scenario: "latest run passed", status: "passed", eligible: false },
    { scenario: "latest run failed", status: "failed", eligible: true },
    { scenario: "latest run cancelled", status: "cancelled", eligible: true },
  ] satisfies Array<
    { scenario: string; eligible: boolean; status?: SplitRunPhase["status"] } & Partial<SplitRunFixture>
  >)(
    "checks fixture-only custom stage eligibility: $scenario",
    ({ scenario: _, eligible, status, ...stageOverrides }) => {
      const run: SplitRunPhase = {
        id: "qa-run",
        name: "Update Docs",
        componentName: "Update Docs",
        appId: "qa-manual",
        columnKey: "custom-qa",
        status: "passed",
        duration: "1s",
        artifacts: [],
        stream: [],
        canvasSteps: [],
      };
      renderConsole(
        {
          ...SPLIT_RUN_RUNNING,
          currentStageKey: "custom-qa",
          stageColumns: [{ id: "custom-qa", title: "QA" }],
          manualStageAppIds: ["qa-manual"],
          phases: status
            ? [
                { ...run, id: "qa-older", status: status === "passed" ? "failed" : "passed" },
                { ...run, status },
                { ...run, id: "qa-history", status: status === "passed" ? "failed" : "passed", historyRun: true },
              ]
            : [],
          ...stageOverrides,
        },
        {
          organizationId: "org-1",
          factoryId: "factory-1",
          orderId: "task-1",
          canStopRun: true,
          manualCustomAutomations: [{ id: "qa-manual", name: "Update Docs", columnKey: "custom-qa" }],
        },
      );
      const action = within(screen.getByTestId("redesign-console-column-custom-qa")).queryByRole("button", {
        name: "Run",
      });
      if (eligible) expect(action).toBeEnabled();
      else expect(action).toBeNull();
    },
  );

  it("offers only Backlog manual actions for a Backlog task", () => {
    renderConsole(splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, { demoArtifacts: false }), {
      organizationId: "org-1",
      factoryId: "factory-1",
      orderId: DRAFT_WORK_ORDER.id,
      canStopRun: true,
      manualCustomAutomations,
    });
    expect(within(screen.getByTestId("redesign-console-column-backlog")).getByText("Inspect task")).toBeInTheDocument();
    expect(screen.queryByText("Inspect pull request")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Run/ })).toBeEnabled();
  });

  it.each([false, true])("offers Verify manual actions while PR feedback is active: %s", (activeFeedback) => {
    const order = {
      ...BOARD_IMPLEMENT_NOTIFY_ORDER,
      id: "wo-verify-manual",
      lineDispatches: BOARD_IMPLEMENT_NOTIFY_ORDER.lineDispatches?.map((dispatch) => ({
        ...dispatch,
        state: "STATE_FINISHED" as const,
        result: "RESULT_PASSED" as const,
      })),
      pullRequests: [
        {
          id: "pr-1",
          workOrderId: "wo-verify-manual",
          state: "STATE_OPEN" as const,
          url: "https://github.com/acme/app/pull/1",
        },
      ],
    };
    const fixture = splitRunFixtureForWorkOrder(order, {
      demoArtifacts: false,
      prFeedbackRuns: activeFeedback
        ? [
            {
              canvasId: "feedback",
              handlerName: "Address PR feedback",
              run: { id: "feedback-run", state: "STATE_STARTED" },
            },
          ]
        : [],
    });
    if (activeFeedback) expect(fixture.footer.attentionCard).not.toBe(true);
    renderConsole(fixture, {
      organizationId: "org-1",
      factoryId: "factory-1",
      orderId: order.id,
      canStopRun: true,
      manualCustomAutomations,
    });
    expect(
      within(screen.getByTestId("redesign-console-column-verify")).getByText("Inspect pull request"),
    ).toBeInTheDocument();
    expect(screen.queryByText("Inspect task")).not.toBeInTheDocument();
  });

  it.each(["RESULT_FAILED", "RESULT_PR_CLOSED"] as const)("offers Done manual actions for %s", (result) => {
    const order = { ...CLOSED_FAILED_WORK_ORDER, id: `wo-done-${result}`, result };
    renderConsole(splitRunFixtureForWorkOrder(order, { demoArtifacts: false }), {
      organizationId: "org-1",
      factoryId: "factory-1",
      orderId: order.id,
      canStopRun: true,
      manualCustomAutomations,
    });
    expect(within(screen.getByTestId("redesign-console-column-done")).getByText("Close the books")).toBeInTheDocument();
  });
});
