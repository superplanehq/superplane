import type { FactoriesWorkOrder, FactoriesWorkOrderExecution, FactoriesWorkOrderLineDispatch } from "@/api-client";
import { createOrgUserDisplayLookup } from "@/lib/orgUserDisplay";
import { describe, expect, it } from "bun:test";

import {
  APPROVAL_WORK_ORDER,
  DRAFT_WORK_ORDER,
  INGEST_DRAFT_WORK_ORDER,
  LINE_RUN_IMPLEMENT_NOTIFY_ID,
  OPEN_WORK_ORDER,
  RUNNING_WORK_ORDER,
  SENTRY_DRAFT_WORK_ORDER,
  SLACK_DRAFT_WORK_ORDER,
} from "../../__fixtures__/factoryPageResponses";
import {
  BOARD_DONE_CANCELED_ORDER,
  BOARD_DONE_REJECTED_ORDER,
  BOARD_IMPLEMENT_FAILED_ORDER,
  BOARD_IMPLEMENT_NOTIFY_ORDER,
} from "../../__fixtures__/lineMetricsBoardOrders";
import {
  LINE_BOARD_DONE_RECEIPTS_ORDER,
  LINE_BOARD_VERIFY_ENUM_ORDER,
  LINE_BOARD_VERIFY_PR_REVIEW_ORDER,
} from "../../__fixtures__/lineMetricsFactoriesFixture";
import {
  OPEN_WORK_ORDER_CHECKS,
  RUNNING_WORK_ORDER_CHECKS,
  VERIFY_STEP_CHECKS,
} from "../../__fixtures__/workOrderCheckFixtures";
import { REVIEW_CANDIDATE_WORK_ORDERS } from "../onboarding/first-run/reviewCandidates";
import { splitRunDecisionTone } from "./splitRunFooter";
import { columnAppCheckRunsToDescribe, splitRunFixtureForWorkOrder, splitRunStatusLabel } from "./splitRunMocks";
import { isPullRequestReviewFooter } from "./splitRunPullRequestReview";

function mergeConfidenceCheck(runId = "run-merge") {
  return {
    id: "check-merge",
    key: "merge-confidence",
    name: "Merge confidence",
    score: 4,
    maxScore: 5,
    level: "LEVEL_POSITIVE" as const,
    automation: { appId: "app-merge", appName: "Merge confidence" },
    runId,
    updatedAt: "2026-08-26T11:10:00Z",
  };
}

function dispatch(state: FactoriesWorkOrderLineDispatch["state"], stepExecutions: FactoriesWorkOrderExecution[]) {
  return {
    id: "dispatch-1",
    line: { id: "line-1", name: "plan-and-implement" },
    state,
    stepExecutions,
  };
}

function order(overrides: FactoriesWorkOrder): FactoriesWorkOrder {
  return { id: "wo-1", ...overrides };
}

function artifactNames(artifacts: Array<{ data?: Record<string, unknown> }> | undefined): string[] {
  return (artifacts ?? []).map((artifact) => {
    const data = artifact.data ?? {};
    if (typeof data.name === "string") {
      return data.name;
    }
    if (typeof data.number === "number") {
      return `#${data.number}`;
    }
    return typeof data.title === "string" ? data.title : "";
  });
}

function outputNames(
  phase:
    | {
        artifacts?: Array<{ data?: Record<string, unknown> }>;
        stream?: Array<{ pullRequest?: { number?: string | number } }>;
      }
    | undefined,
): string[] {
  const fromPullRequests = (phase?.stream ?? []).flatMap((line) => {
    const number = String(line.pullRequest?.number ?? "")
      .replace(/^#/, "")
      .trim();
    return number ? [`#${number}`] : [];
  });
  return [...artifactNames(phase?.artifacts), ...fromPullRequests];
}

describe("splitRunFixtureForWorkOrder", () => {
  it("uses the designed running fixture when the order is missing", () => {
    const fixture = splitRunFixtureForWorkOrder();
    expect(fixture.title).toBe("Add refund reconciliation test");
    expect(fixture.currentPhaseId).toBe("implement");
    expect(fixture.phases.map((phase) => [phase.name, phase.status])).toEqual([
      ["Backlog", "passed"],
      ["Implement", "running"],
    ]);
  });

  it("maps the running reconciliation card from the work-order execution", () => {
    const fixture = splitRunFixtureForWorkOrder(RUNNING_WORK_ORDER);
    expect(fixture.title).toBe("Add refund reconciliation test");
    expect(fixture.costUsd).toBe("$0.73");
    expect(fixture.tokensLabel).toBe("2.7k tokens");
    expect(fixture.lineStatus).toBe("running");
    expect(fixture.currentPhaseId).toMatch(/^implement-/);
    expect(fixture.phases.map((phase) => [phase.id, phase.name, phase.status])).toEqual([
      ["ingest", "Ingest", "passed"],
      ["analyze", "Analyze", "passed"],
      ["plan", "Create plan", "passed"],
      ["score", "Score", "passed"],
      ["implement-0", "Implement", "running"],
    ]);
    expect(fixture.phases.find((phase) => phase.id === "ingest")?.artifacts).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          type: "TYPE_MARKDOWN",
          data: expect.objectContaining({ name: "details.md", body: RUNNING_WORK_ORDER.description }),
        }),
        expect.objectContaining({
          type: "TYPE_LINK",
          data: expect.objectContaining({ title: "RF-103" }),
        }),
      ]),
    );
    expect(fixture.waitingNotes).toEqual([]);
    expect(fixture.footerTone).toBe("running");
    expect(fixture.footer.note?.headline).toBe("Implementation in progress");
    expect(fixture.footer.run).toEqual({
      appId: "app-refund-implementer",
      runId: RUNNING_WORK_ORDER.lineDispatches?.[0]?.stepExecutions?.[0]?.run?.id,
    });
    expect(fixture.footer.actions.map((action) => action.label)).toEqual([]);
    expect(fixture.checks).toMatchObject([{ id: "wo-running-refunds-confidence", name: "Confidence score", score: 4 }]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "plan"))).toEqual(["plan.md"]);
    expect(fixture.phases.find((phase) => phase.id === "score")?.checks?.[0]).toMatchObject({
      name: "Confidence score",
      score: 4,
    });
  });

  it("maps the running reconciliation Implement phase from the work-order execution", () => {
    const fixture = splitRunFixtureForWorkOrder(RUNNING_WORK_ORDER);
    const implement = fixture.phases.find((phase) => phase.name === "Implement");

    expect(implement?.status).toBe("running");
    expect(implement?.costCents).toBe("28");
    expect(implement?.totalTokens).toBe("900");
    expect(implement?.model).toBe("anthropic/claude-sonnet-4-6");
    expect(implement?.componentName).toBe("Implementation");
    expect(implement?.appId).toBe("app-refund-implementer");
    expect(implement?.runId).toBe(RUNNING_WORK_ORDER.lineDispatches?.[0]?.stepExecutions?.[0]?.run?.id);
    expect(implement?.stream.map((line) => line.componentName)).toEqual(["Implementation"]);
    expect(outputNames(implement)).toEqual(["feature/rf-103", "#503"]);
  });

  it.each([
    ["STATE_FINISHED", "RESULT_PASSED", "passed", "passed"],
    ["STATE_FINISHED", "RESULT_FAILED", "failed", "failed"],
    ["STATE_STARTED", "RESULT_UNKNOWN", "running", "running"],
    ["STATE_PENDING", "RESULT_UNKNOWN", "—", "pending"],
    ["STATE_FINISHED", "RESULT_UNKNOWN", "—", "pending"],
    ["STATE_FINISHED", "RESULT_CANCELLED", "—", "pending"],
  ] as const)("maps %s / %s to stream action %s and canvas status %s", (state, result, action, canvasStatus) => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        state: "STATE_OPEN",
        lineDispatches: [dispatch("STATE_ACTIVE", [{ step: "Implement", state, result }])],
      }),
      { demoArtifacts: false },
    );
    const implement = fixture.phases.find((phase) => phase.id === "implement-0");

    expect(implement?.stream[0]?.action).toBe(action);
    expect(implement?.canvasSteps[0]?.status).toBe(canvasStatus);
  });

  it("keeps the execution presentation with and without demo artifacts", () => {
    const task = order({
      state: "STATE_OPEN",
      lineDispatches: [
        dispatch("STATE_FINISHED", [
          {
            id: "e-impl",
            step: "Implement",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: new Date(2026, 7, 28, 12, 0, 0).toISOString(),
            updatedAt: new Date(2026, 7, 28, 12, 0, 8).toISOString(),
          },
        ]),
      ],
    });
    const demo = splitRunFixtureForWorkOrder(task, { demoArtifacts: true }).phases.find(
      (phase) => phase.id === "implement-0",
    );
    const live = splitRunFixtureForWorkOrder(task, { demoArtifacts: false }).phases.find(
      (phase) => phase.id === "implement-0",
    );

    expect(demo?.stream[0]).toMatchObject({
      id: "e-impl",
      at: "12:00:08",
      componentName: "Implementation",
      status: "passed",
      duration: "8s",
      detail: "Implement",
      kind: "action",
      componentType: "Implementation",
      iconSlug: "box",
      artifact: { type: "TYPE_BRANCH", data: { name: "feature/wo-1" } },
      pullRequest: { number: "400", state: "STATE_OPEN" },
    });
    expect(demo?.canvasSteps[0]).toMatchObject({ id: "e-impl", componentName: "Implementation", duration: "8s" });
    expect(live?.stream[0]?.artifact).toBeUndefined();
    expect(live?.stream[0]?.pullRequest).toBeUndefined();
    expect(live).toEqual({
      ...demo,
      artifacts: [],
      stream: [{ ...demo?.stream[0], artifact: undefined, pullRequest: undefined }],
    });
  });

  it("uses nullish execution ID and timestamp fallbacks for stream lines", () => {
    const createdAt = new Date(2026, 7, 28, 12).toISOString();
    const fixture = splitRunFixtureForWorkOrder(
      order({
        state: "STATE_OPEN",
        lineDispatches: [
          dispatch("STATE_ACTIVE", [
            { step: "Planning", stepIndex: 0, state: "STATE_PENDING", createdAt },
            { step: "Implement", stepIndex: 1, state: "STATE_PENDING", id: "", createdAt, updatedAt: "" },
            { step: "Verify", stepIndex: 2, state: "STATE_PENDING" },
          ]),
        ],
      }),
      { demoArtifacts: false },
    );

    expect(fixture.phases.slice(-3).map((phase) => phase.stream.map(({ id, at }) => [id, at]))).toEqual([
      [["Planning", "12:00:00"]],
      [["", "—"]],
      [["Verify", "—"]],
    ]);
    expect(fixture.phases.at(-1)?.canvasSteps[0]?.duration).toBeUndefined();
  });

  it("prefers reported step models over the Start override", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        lineDispatches: [
          {
            ...dispatch("STATE_FINISHED", [
              {
                id: "exec-1",
                step: "implement",
                stepIndex: 0,
                state: "STATE_FINISHED",
                result: "RESULT_PASSED",
                models: ["openai/gpt-4.1"],
              },
            ]),
            model: "anthropic/claude-sonnet-4-6",
            thinkingLevel: "medium",
          },
        ],
      }),
    );
    const implement = fixture.phases.find((phase) => phase.name === "Implement");
    expect(implement?.model).toBe("openai/gpt-4.1");
    expect(implement?.thinkingLevel).toBe("medium");
  });

  it("keeps an older line's thinking when a later dispatch uses another level", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        lineDispatches: [
          {
            ...dispatch("STATE_FINISHED", [
              {
                id: "exec-old",
                step: "implement",
                stepIndex: 0,
                state: "STATE_FINISHED",
                result: "RESULT_PASSED",
                models: ["openai/gpt-4.1"],
                createdAt: "2026-08-28T12:00:00Z",
              },
            ]),
            id: "dispatch-old",
            thinkingLevel: "medium",
          },
          {
            ...dispatch("STATE_ACTIVE", [
              {
                id: "exec-new",
                step: "implement",
                stepIndex: 0,
                state: "STATE_STARTED",
                result: "RESULT_UNKNOWN",
                models: ["openai/gpt-5"],
                createdAt: "2026-08-28T13:00:00Z",
              },
            ]),
            id: "dispatch-new",
            thinkingLevel: "high",
          },
        ],
      }),
      { demoArtifacts: false },
    );

    expect(fixture.phases.find((phase) => phase.historyRun && phase.name === "Implement")).toMatchObject({
      model: "openai/gpt-4.1",
      thinkingLevel: "medium",
    });
    expect(fixture.phases.find((phase) => !phase.historyRun && phase.name === "Implement")).toMatchObject({
      model: "openai/gpt-5",
      thinkingLevel: "high",
    });
  });

  it("keeps a single Backlog ingest row on an ingest draft", () => {
    const fixture = splitRunFixtureForWorkOrder(INGEST_DRAFT_WORK_ORDER);
    expect(fixture.phases.map((phase) => phase.id)).toEqual(["backlog"]);
  });

  it("puts complete ingest analysis on a scored review draft", () => {
    const fixture = splitRunFixtureForWorkOrder(REVIEW_CANDIDATE_WORK_ORDERS[0]);
    expect(fixture.phases.map((phase) => phase.id)).toEqual(["ingest", "analyze", "plan", "score"]);
    expect(fixture.footerTone).toBe("draft");
    expect(fixture.phases.find((phase) => phase.id === "score")?.checks?.[0]).toMatchObject({
      name: "Confidence score",
      score: 5,
      summary: "This issue is a good fit for an agent on this factory line.",
    });
    expect(fixture.checks[0]).toMatchObject({
      name: "Confidence score",
      summary: "This issue is a good fit for an agent on this factory line.",
    });
    expect(fixture.checks[0]?.analysis).toContain("The automation read this GitHub issue.");
    expect(fixture.checks[0]?.analysis).toContain("how suitable the work is for an agent");
    expect(outputNames(fixture.phases.find((phase) => phase.id === "plan"))).toEqual(["plan.md"]);
  });

  it("uses the ready-band note on a scored draft footer", () => {
    const fixture = splitRunFixtureForWorkOrder(REVIEW_CANDIDATE_WORK_ORDERS[0]);
    const note = fixture.footer.note;

    expect(note?.headline).toBe("This task is ready to start");
    expect(note?.text).toContain("Review the summary and the plan");
    expect(fixture.footer.confidenceScore).toBe(5);
    expect(fixture.footer.actions.map((action) => action.label)).toEqual(["Archive", "Start"]);
  });

  it("pins a pull request review on a waiting implement card", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Ship idempotent refund retries",
        state: "STATE_OPEN",
        statusNotes: OPEN_WORK_ORDER.statusNotes,
        lineDispatches: [
          dispatch("STATE_FINISHED", [
            { id: "e-impl", step: "Implement", stepIndex: 0, state: "STATE_FINISHED", result: "RESULT_PASSED" },
          ]),
        ],
      }),
    );
    expect(fixture.footerTone).toBe("waiting");
    expect(fixture.waitingNotes.map((note) => note.headline)).toEqual(["Waiting for user review"]);
    expect(fixture.waitingNotes[0]?.cta?.label).toBe("Review PR #6812");
    expect(fixture.footer.note?.headline).toBe("Waiting for user review");
    expect(fixture.footer.attentionCard).toBe(true);
    expect(fixture.footer.actions.map((action) => action.label)).toEqual(["Reject", "Approve"]);
    expect(fixture.checks).toEqual([]);
  });

  it("omits the decision strip when a waiting order has no notes", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Ship idempotent refund retries",
        state: "STATE_OPEN",
        assignees: [{ id: "user-1", name: "Ada Lovelace" }],
        lineDispatches: [
          dispatch("STATE_FINISHED", [
            { id: "e-impl", step: "Implement", stepIndex: 0, state: "STATE_FINISHED", result: "RESULT_PASSED" },
          ]),
        ],
      }),
    );
    expect(fixture.footerTone).toBe("waiting");
    expect(fixture.waitingNotes).toEqual([]);
    expect(fixture.footer.note).toBeUndefined();
    expect(fixture.footer.attentionCard).toBeUndefined();
    expect(fixture.footer.actions).toEqual([]);
  });

  it("derives pull request review from a tracked pull request when status notes are missing", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Ship idempotent refund retries",
        state: "STATE_OPEN",
        pullRequests: [
          {
            id: "pr-6812",
            workOrderId: "wo-1",
            number: "6812",
            url: "https://github.com/acme/payments/pull/6812",
            state: "STATE_OPEN",
          },
        ],
        lineDispatches: [
          dispatch("STATE_FINISHED", [
            { id: "e-impl", step: "Implement", stepIndex: 0, state: "STATE_FINISHED", result: "RESULT_PASSED" },
          ]),
        ],
      }),
    );

    expect(fixture.waitingNotes).toEqual([]);
    expect(isPullRequestReviewFooter(fixture.footer)).toBe(true);
    expect(fixture.footer.note?.cta).toEqual({
      label: "Review PR #6812",
      href: "https://github.com/acme/payments/pull/6812",
    });
  });

  it("does not treat a missing execution step index as the first step", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        state: "STATE_OPEN",
        title: "Later step",
        lineDispatches: [
          dispatch("STATE_ACTIVE", [
            { id: "e-plan", step: "Planning", stepIndex: 0, state: "STATE_FINISHED", result: "RESULT_PASSED" },
            { id: "e-impl", step: "Implement", state: "STATE_FINISHED", result: "RESULT_FAILED" },
            { id: "e-verify", step: "Verify", stepIndex: 2, state: "STATE_STARTED", result: "RESULT_UNKNOWN" },
          ]),
        ],
      }),
    );

    const implement = fixture.phases.find((phase) => phase.name === "Implement");
    expect(implement?.status).toBe("failed");
    expect(implement?.stepIndex).toBeUndefined();
    expect(fixture.currentStepIndex).toBe(2);
  });

  it("keeps a waiting state bar after a finished unnamed step while the order waits", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "dasdas",
        state: "STATE_OPEN",
        assignees: [{ id: "user-1", name: "test test" }],
        lineDispatches: [
          dispatch("STATE_FINISHED", [
            { id: "e-1", step: "dasdasdas", stepIndex: 0, state: "STATE_FINISHED", result: "RESULT_PASSED" },
          ]),
        ],
      }),
    );
    expect(fixture.footerTone).toBe("waiting");
    expect(fixture.waitingNotes).toEqual([]);
    expect(fixture.footer.sentence).toBe("This task is waiting.");
  });

  it("puts risk score and code quality on the verify step", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Verify job",
        state: "STATE_OPEN",
        lineDispatches: [
          dispatch("STATE_ACTIVE", [
            { id: "e-impl", step: "Implement", stepIndex: 0, state: "STATE_FINISHED", result: "RESULT_PASSED" },
            { id: "e-verify", step: "Verify", stepIndex: 1, state: "STATE_STARTED", result: "RESULT_UNKNOWN" },
          ]),
        ],
      }),
      { checks: OPEN_WORK_ORDER_CHECKS },
    );
    const verify = fixture.phases.find((phase) => phase.id === "verify-1");
    expect(verify?.checks?.map((check) => check.name)).toEqual(["Blast radius", "Code quality"]);
    expect(fixture.phases.find((phase) => phase.id === "implement-0")?.checks).toBeUndefined();
    expect(fixture.checks.map((check) => check.name)).toEqual([
      "Blast radius",
      "Code quality",
      "Test coverage",
      "Confidence score",
      "CI",
    ]);
  });

  it("puts the checks that an agent reported on the step of its run", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Agent checks",
        state: "STATE_OPEN",
        lineDispatches: [
          dispatch("STATE_FINISHED", [
            {
              id: "e-impl",
              step: "Implement",
              stepIndex: 0,
              state: "STATE_FINISHED",
              result: "RESULT_PASSED",
              run: { id: "run-impl" },
            },
          ]),
        ],
      }),
      {
        demoArtifacts: false,
        checks: [
          { id: "c-plan", key: "clarity", name: "Clarity score", level: "LEVEL_POSITIVE", score: 3, runId: "run-plan" },
          { id: "c-spec", key: "spec", name: "Spec coverage", level: "LEVEL_POSITIVE", score: 5, runId: "run-impl" },
        ],
      },
    );
    const implement = fixture.phases.find((phase) => phase.id === "implement-0");
    expect(implement?.checks?.map((check) => check.name)).toEqual(["Spec coverage"]);
  });

  it("shows no verify checks when the API supplies none", () => {
    const verify = splitRunFixtureForWorkOrder(
      order({
        title: "Verify job",
        state: "STATE_OPEN",
        lineDispatches: [
          dispatch("STATE_ACTIVE", [
            { id: "e-verify", step: "Verify", stepIndex: 2, state: "STATE_STARTED", result: "RESULT_UNKNOWN" },
          ]),
        ],
      }),
      { checks: [] },
    );
    expect(verify.phases.find((phase) => phase.id === "verify-2")?.checks).toEqual([]);
    expect(verify.checks).toEqual([]);

    const done = splitRunFixtureForWorkOrder(
      order({
        title: "Done job",
        state: "STATE_CLOSED",
        result: "RESULT_COMPLETED",
        lineDispatches: [
          dispatch("STATE_FINISHED", [
            { id: "e-done", step: "Done", stepIndex: 3, state: "STATE_FINISHED", result: "RESULT_PASSED" },
          ]),
        ],
      }),
    );
    expect(done.checks).toEqual([]);
    expect(done.waitingNotes).toEqual([]);
    expect(done.footerTone).toBe("done");
    expect(done.footer.sentence).toBe("Task completed successfully.");
    expect(done.footer.actions).toEqual([]);
    expect(done.footer.note).toEqual({
      headline: "This task succeeded",
      text: "The work is done. The result met the goal.",
    });
  });

  it("keeps a completed order on the done footer when a leftover step failed", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Done job",
        state: "STATE_CLOSED",
        result: "RESULT_COMPLETED",
        lineDispatches: [
          dispatch("STATE_FINISHED", [
            { id: "e-done", step: "Implement", stepIndex: 0, state: "STATE_FINISHED", result: "RESULT_FAILED" },
          ]),
        ],
      }),
    );

    expect(fixture.footerTone).toBe("done");
    expect(fixture.footer.actions).toEqual([]);
    expect(fixture.footer.status).toBe("completed");
  });

  it("uses the newest dispatch on the viewed line", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Two-line order",
        state: "STATE_OPEN",
        lineDispatches: [
          {
            id: "d-other",
            createdAt: "2026-08-21T12:00:00.000Z",
            line: { id: "line-other", name: "other-line" },
            state: "STATE_FINISHED",
            stepExecutions: [
              { id: "e-other", step: "Implement", stepIndex: 1, state: "STATE_FINISHED", result: "RESULT_PASSED" },
            ],
          },
          {
            id: "d-viewed",
            createdAt: "2026-08-21T11:00:00.000Z",
            line: { id: "line-1", name: "plan-and-implement" },
            state: "STATE_ACTIVE",
            stepExecutions: [
              { id: "e-impl", step: "Implement", stepIndex: 0, state: "STATE_STARTED", result: "RESULT_UNKNOWN" },
            ],
          },
        ],
      }),
      { lineId: "line-1" },
    );
    expect(fixture.lineName).toBe("plan-and-implement");
    expect(fixture.currentPhaseId).toMatch(/^implement-/);
    expect(fixture.phases.some((phase) => phase.name === "Implement")).toBe(true);
  });

  it("keeps earlier passed steps when the latest dispatch only reran a later step", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Improve AGENTS.md",
        state: "STATE_OPEN",
        lineDispatches: [
          {
            id: "d-full",
            createdAt: "2026-08-25T20:00:00.000Z",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_FINISHED",
            steps: [{ name: "Planning" }, { name: "Implementation", stepIndex: 1 }, { name: "", stepIndex: 2 }],
            stepExecutions: [
              { id: "e-plan", step: "Planning", state: "STATE_FINISHED", result: "RESULT_PASSED" },
              {
                id: "e-impl-old",
                step: "Implementation",
                stepIndex: 1,
                state: "STATE_FINISHED",
                result: "RESULT_FAILED",
              },
            ],
          },
          {
            id: "d-rerun",
            createdAt: "2026-08-25T21:00:00.000Z",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_FINISHED",
            steps: [{ name: "" }, { name: "Implementation", stepIndex: 1 }, { name: "", stepIndex: 2 }],
            stepExecutions: [
              {
                id: "e-impl-new",
                step: "Implementation",
                stepIndex: 1,
                state: "STATE_FINISHED",
                result: "RESULT_FAILED",
              },
            ],
          },
        ],
      }),
      { lineId: "line-1" },
    );

    expect(fixture.phases.map((phase) => phase.name)).toEqual(expect.arrayContaining(["Planning", "Implement"]));
  });

  it("prefers an older active dispatch over a newer finished rerun", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Improve AGENTS.md",
        state: "STATE_OPEN",
        lineDispatches: [
          {
            id: "d-full",
            createdAt: "2026-08-25T20:00:00.000Z",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_ACTIVE",
            stepExecutions: [
              { id: "e-plan", step: "Planning", state: "STATE_FINISHED", result: "RESULT_PASSED" },
              {
                id: "e-impl-new",
                step: "Implementation",
                stepIndex: 1,
                state: "STATE_STARTED",
                result: "RESULT_UNKNOWN",
              },
            ],
          },
          {
            id: "d-rerun",
            createdAt: "2026-08-25T21:00:00.000Z",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_FINISHED",
            stepExecutions: [
              {
                id: "e-impl-old",
                step: "Implementation",
                stepIndex: 1,
                state: "STATE_FINISHED",
                result: "RESULT_FAILED",
              },
            ],
          },
        ],
      }),
      { lineId: "line-1" },
    );

    expect(fixture.phases.map((phase) => phase.name)).toEqual(expect.arrayContaining(["Planning", "Implement"]));
    const current = fixture.phases.find((phase) => phase.id === fixture.currentPhaseId);
    expect(current?.name).toBe("Implement");
    expect(current?.status).toBe("running");
    const implementRuns = fixture.phases.filter((phase) => phase.name === "Implement");
    expect(implementRuns.map((phase) => phase.status).sort()).toEqual(["failed", "running"]);
  });

  it("gives a rerun of the same step its own phase and run", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Test work order 2",
        state: "STATE_OPEN",
        lineDispatches: [
          {
            id: "d-1",
            createdAt: "2026-08-26T05:58:02.000Z",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_ACTIVE",
            stepExecutions: [
              {
                id: "e-plan",
                step: "Planning",
                state: "STATE_FINISHED",
                result: "RESULT_PASSED",
                run: { id: "run-plan" },
              },
              {
                id: "e-impl-old",
                step: "Implementation",
                stepIndex: 1,
                state: "STATE_FINISHED",
                result: "RESULT_FAILED",
                run: { id: "run-old" },
              },
              {
                id: "e-impl-new",
                step: "Implementation",
                stepIndex: 1,
                state: "STATE_STARTED",
                result: "RESULT_UNKNOWN",
                run: { id: "run-new" },
              },
            ],
          },
        ],
      }),
      { lineId: "line-1" },
    );

    const implementPhases = fixture.phases.filter((phase) => phase.name === "Implement");
    expect(implementPhases).toHaveLength(2);
    expect(implementPhases[0].id).not.toBe(implementPhases[1].id);
    expect(implementPhases[0].runId).toBe("run-old");
    expect(implementPhases[1].runId).toBe("run-new");
    expect(implementPhases[1].status).toBe("running");
    expect(fixture.currentPhaseId).toBe(implementPhases[1].id);
  });

  it("puts a webhook run that attached to the task in its stage", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        state: "STATE_OPEN",
        lineDispatches: [
          {
            id: "d-1",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_FINISHED",
            currentStageKey: "custom-approval",
            stages: [{ key: "custom-approval", name: "Awaiting approval" }],
            stepExecutions: [],
          },
        ],
        attachedRuns: [
          {
            id: "run-gate",
            step: "Approval gate",
            stepIndex: -1,
            stageKey: "custom-approval",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            run: { id: "run-gate", appId: "app-gate", appName: "Approval gate" },
          },
        ],
      }),
      { lineId: "line-1" },
    );

    const phase = fixture.phases.find((candidate) => candidate.runId === "run-gate");
    expect(phase).toEqual(
      expect.objectContaining({ columnKey: "custom-approval", appId: "app-gate", componentName: "Approval gate" }),
    );
    expect(phase?.stepIndex).toBeUndefined();
  });

  it("names an attached run after its automation, not a built-in stage that matches its name", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        state: "STATE_OPEN",
        attachedRuns: [
          {
            id: "run-decision",
            step: "Decision log",
            stepIndex: -1,
            stageKey: "custom-approval",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            run: { id: "run-decision", appId: "app-decision", appName: "Decision log" },
          },
        ],
      }),
    );

    const phase = fixture.phases.find((candidate) => candidate.runId === "run-decision");
    expect(phase).toEqual(expect.objectContaining({ name: "Decision log", columnKey: "custom-approval" }));
  });

  it("names each custom Backlog run after its automation", () => {
    const fixture = splitRunFixtureForWorkOrder(order({ state: "STATE_OPEN" }), {
      demoArtifacts: false,
      columnApps: [{ id: "app-strategy", name: "Strategy", columnKey: "backlog" }],
      backlogCustomRuns: [
        {
          canvasId: "app-strategy",
          workOrderId: "wo-1",
          run: { id: "run-strategy", state: "STATE_FINISHED", result: "RESULT_PASSED" },
        },
      ],
    });

    const phase = fixture.phases.find((candidate) => candidate.runId === "run-strategy");
    expect(phase).toEqual(
      expect.objectContaining({ name: "Strategy", componentName: "Strategy", columnKey: "backlog" }),
    );
  });

  it("keeps runs from earlier dispatches as history phases", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Rerun history",
        state: "STATE_OPEN",
        lineDispatches: [
          {
            id: "d-old",
            createdAt: "2026-08-26T05:00:00.000Z",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_FINISHED",
            stepExecutions: [
              {
                id: "e-impl-old",
                step: "Implement",
                stepIndex: 0,
                createdAt: "2026-08-26T05:00:01.000Z",
                state: "STATE_FINISHED",
                result: "RESULT_CANCELLED",
                run: { id: "run-old", appId: "app-impl" },
              },
            ],
          },
          {
            id: "d-new",
            createdAt: "2026-08-26T06:00:00.000Z",
            line: { id: "line-1", name: "Software delivery" },
            state: "STATE_ACTIVE",
            stepExecutions: [
              {
                id: "e-impl-new",
                step: "Implement",
                stepIndex: 0,
                createdAt: "2026-08-26T06:00:01.000Z",
                state: "STATE_STARTED",
                result: "RESULT_UNKNOWN",
                run: { id: "run-new", appId: "app-impl" },
              },
            ],
          },
        ],
      }),
      { lineId: "line-1" },
    );

    const implementPhases = fixture.phases.filter((phase) => phase.name === "Implement");
    expect(implementPhases.map((phase) => phase.runId)).toEqual(["run-old", "run-new"]);
    expect(implementPhases[0].id).not.toBe(implementPhases[1].id);
    expect(implementPhases[0].status).toBe("cancelled");
    expect(fixture.currentPhaseId).toBe(implementPhases[1].id);
  });

  it("uses supplied checks instead of the fixture pills", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Verify job",
        state: "STATE_OPEN",
        lineDispatches: [
          dispatch("STATE_ACTIVE", [
            { id: "e-verify", step: "Verify", stepIndex: 2, state: "STATE_STARTED", result: "RESULT_UNKNOWN" },
          ]),
        ],
      }),
      { checks: [] },
    );
    expect(fixture.checks).toEqual([]);
  });

  it("opens a running implement on the current phase and hides later steps", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Implement job",
        state: "STATE_OPEN",
        lineDispatches: [
          dispatch("STATE_ACTIVE", [
            { id: "e-impl", step: "Implement", stepIndex: 0, state: "STATE_STARTED", result: "RESULT_UNKNOWN" },
          ]),
        ],
      }),
    );

    expect(fixture.title).toBe("Implement job");
    expect(fixture.lineStatus).toBe("running");
    expect(fixture.phases.map((phase) => [phase.name, phase.status])).toEqual([
      ["Backlog", "passed"],
      ["Implement", "running"],
    ]);
    expect(fixture.currentPhaseId).toBe("implement-0");
    expect(fixture.phases.at(-1)?.canvasSteps.at(-1)?.status).toBe("running");
  });

  it("marks a pending pull-request step as waiting", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Waiting job",
        state: "STATE_OPEN",
        lineDispatches: [
          dispatch("STATE_FINISHED", [
            { id: "e-impl", step: "Implement", stepIndex: 0, state: "STATE_FINISHED", result: "RESULT_PASSED" },
            { id: "e-pr", step: "Open pull request", stepIndex: 1, state: "STATE_PENDING", result: "RESULT_UNKNOWN" },
          ]),
        ],
      }),
    );

    expect(fixture.lineStatus).toBe("running");
    expect(fixture.phases.at(-1)?.status).toBe("pending");
    expect(splitRunStatusLabel(fixture.phases.at(-1)!.status)).toBe("Pending");
  });

  it("does not treat an earlier failed step as the current footer when a later step passed", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Chore: Add health check endpoint",
        state: "STATE_OPEN",
        lineDispatches: [
          dispatch("STATE_FINISHED", [
            {
              id: "e-impl-5",
              step: "Implement",
              stepIndex: 5,
              state: "STATE_FINISHED",
              result: "RESULT_FAILED",
              updatedAt: "2026-08-28T10:00:00.000Z",
            },
            {
              id: "e-impl-6",
              step: "Implement",
              stepIndex: 6,
              state: "STATE_FINISHED",
              result: "RESULT_CANCELLED",
              updatedAt: "2026-08-28T10:10:00.000Z",
            },
            {
              id: "e-impl-7",
              step: "Implement",
              stepIndex: 7,
              state: "STATE_FINISHED",
              result: "RESULT_PASSED",
              updatedAt: "2026-08-28T11:00:00.000Z",
            },
          ]),
        ],
      }),
    );

    expect(fixture.footerTone).toBe("waiting");
    expect(fixture.waitingNotes).toEqual([]);
    expect(fixture.footer.note).toBeUndefined();
    expect(fixture.footer.actions).toEqual([]);
  });

  it("marks a failed implement step as failed", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Failed job",
        state: "STATE_OPEN",
        lineDispatches: [
          dispatch("STATE_FINISHED", [
            { id: "e-impl", step: "Implement", stepIndex: 0, state: "STATE_FINISHED", result: "RESULT_FAILED" },
          ]),
        ],
      }),
    );

    expect(fixture.lineStatus).toBe("waiting");
    expect(fixture.phases.at(-1)?.name).toBe("Implement");
    expect(fixture.phases.at(-1)?.status).toBe("failed");
    expect(fixture.phases.at(-1)?.canvasSteps.at(-1)?.status).toBe("failed");
    expect(fixture.footerTone).toBe("failed");
    expect(fixture.waitingNotes.map((note) => note.headline)).toEqual(["Implement did not pass"]);
    expect(fixture.waitingNotes[0]?.text).toBe(
      "This automation did not finish. Fix the error, then run this step again.",
    );
    expect(fixture.waitingNotes[0]?.cta?.label).toBe("View run details");
    expect(fixture.footer.attentionCard).toBe(true);
    expect(fixture.footer.actions.map((action) => action.label)).toEqual(["Reject", "Rerun"]);
    expect(fixture.checks).toEqual([]);
  });

  it("explains a hosted credit failure when backlog analysis does not start", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "test",
        state: "STATE_DRAFT",
        lineDispatches: [],
      }),
      {
        analysisRuns: [
          {
            canvasId: "canvas-1",
            workOrderId: "wo-1",
            run: {
              id: "run-1",
              state: "STATE_FINISHED",
              result: "RESULT_FAILED",
              createdAt: "2026-09-30T14:37:29Z",
              executions: [
                {
                  id: "exec-1",
                  result: "RESULT_FAILED",
                  resultMessage: "This organization has no hosted credit.",
                },
              ],
            },
          },
        ],
      },
    );

    expect(fixture.footer.note).toMatchObject({
      headline: "No credit",
      text: "This agent run is blocked. The organization has no SuperPlane hosted credit.",
      cta: { label: "Add credits", destination: "billing" },
    });
    expect(fixture.phases.find((phase) => phase.name === "Analysis")?.stream[0]?.detail).toBe(
      "This agent run is blocked. The organization has no SuperPlane hosted credit.",
    );
  });

  it("keeps the credit failure note when an earlier score is still on the draft", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "test",
        state: "STATE_DRAFT",
        lineDispatches: [],
      }),
      {
        demoArtifacts: false,
        checks: [
          { id: "clarity", name: "Clarity score", score: 5, maxScore: 5 },
          { id: "confidence", name: "Confidence score", score: 5, maxScore: 5 },
        ],
        analysisRuns: [
          {
            canvasId: "canvas-1",
            workOrderId: "wo-1",
            run: {
              id: "run-1",
              state: "STATE_FINISHED",
              result: "RESULT_FAILED",
              createdAt: "2026-09-30T14:37:29Z",
              executions: [
                {
                  id: "exec-1",
                  result: "RESULT_FAILED",
                  resultMessage: "This organization has no hosted credit.",
                },
              ],
            },
          },
        ],
      },
    );

    expect(fixture.footer.clarityScore).toBe(5);
    expect(fixture.footer.confidenceScore).toBe(5);
    expect(fixture.footer.note).toMatchObject({
      headline: "No credit",
      text: "This agent run is blocked. The organization has no SuperPlane hosted credit.",
      cta: { label: "Add credits", destination: "billing" },
    });
    expect(splitRunDecisionTone(fixture.footer)).toBe("failed");
  });

  it("explains a hosted credit failure on the failed note", () => {
    const cases = [
      {
        failureReason: "no_hosted_credit",
        text: "This agent run is blocked. The organization has no SuperPlane hosted credit.",
        label: "Add credits",
      },
      {
        failureReason: "hosted_subscription_required",
        text: "This agent run is blocked. Agent runs need an active plan.",
        label: "View billing",
      },
      {
        failureReason: "workspace_budget_empty",
        text: "This agent run is blocked. This workspace has no hosted credit budget left.",
        label: "Open billing",
      },
    ] as const;

    for (const credit of cases) {
      const fixture = splitRunFixtureForWorkOrder(
        order({
          title: "Failed job",
          state: "STATE_OPEN",
          lineDispatches: [
            dispatch("STATE_FINISHED", [
              {
                id: "e-impl",
                step: "Implement",
                stepIndex: 0,
                state: "STATE_FINISHED",
                result: "RESULT_FAILED",
                failureReason: credit.failureReason,
                run: { id: "run-1", appId: "app-1" },
              },
            ]),
          ],
        }),
      );

      expect(fixture.footer.note).toMatchObject({
        headline: "Implement did not pass",
        text: credit.text,
        cta: { label: credit.label, destination: "billing" },
      });
    }
  });

  it("keeps the credit note after the task is closed as failed", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Failed job",
        state: "STATE_CLOSED",
        result: "RESULT_FAILED",
        lineDispatches: [
          dispatch("STATE_FINISHED", [
            {
              id: "e-impl",
              step: "Implement",
              stepIndex: 0,
              state: "STATE_FINISHED",
              result: "RESULT_FAILED",
              failureReason: "no_hosted_credit",
              run: { id: "run-1", appId: "app-1" },
            },
          ]),
        ],
      }),
    );

    expect(fixture.footer.note).toMatchObject({
      headline: "Implement did not pass",
      text: "This agent run is blocked. The organization has no SuperPlane hosted credit.",
      cta: { label: "Add credits", destination: "billing" },
    });
    expect(fixture.footer.actions.map((action) => action.label)).toEqual(["Send to backlog", "Reopen"]);
  });

  it("marks a cancelled implement step as stopped, not waiting", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Stopped job",
        state: "STATE_OPEN",
        lineDispatches: [
          dispatch("STATE_FINISHED", [
            { id: "e-impl", step: "Implement", stepIndex: 0, state: "STATE_FINISHED", result: "RESULT_CANCELLED" },
          ]),
        ],
      }),
    );

    expect(fixture.lineStatus).toBe("waiting");
    expect(fixture.phases.at(-1)?.status).toBe("cancelled");
    expect(splitRunStatusLabel(fixture.phases.at(-1)!.status)).toBe("Stopped");
    expect(fixture.footerTone).toBe("stopped");
    expect(fixture.footer.actions.map((action) => action.label)).toEqual(["Reject", "Rerun"]);
    expect(fixture.footer.note?.cta).toBeUndefined();
    expect(fixture.waitingNotes[0]?.cta).toBeUndefined();
  });

  it("logs a manual create when a person opens a draft", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER);
    const backlog = fixture.phases[0];

    expect(fixture.lineStatus).toBe("pending");
    expect(fixture.currentPhaseId).toBe("backlog");
    expect(fixture.footerTone).toBe("draft");
    expect(backlog).toMatchObject({
      id: "backlog",
      name: "Backlog",
      componentName: "Created manually",
      status: "passed",
      canvasKey: null,
    });
    expect(backlog?.stream.map((line) => line.componentName)).toEqual(["Leonardo DiCaprio created this task."]);
    expect(backlog?.artifacts[0]?.data).toMatchObject({
      name: "description.md",
      body: DRAFT_WORK_ORDER.description,
    });
    expect(backlog?.stream[0]?.artifact?.data).toMatchObject({ name: "description.md" });
    expect(fixture.footer.note?.headline).toBe("This task is ready to start");
    expect(fixture.footer.note?.text).toContain("Then click Start to send it to the line.");
  });

  it("logs GitHub ingest as the backlog source", () => {
    const fixture = splitRunFixtureForWorkOrder(INGEST_DRAFT_WORK_ORDER);
    const backlog = fixture.phases[0];

    expect(backlog).toMatchObject({
      name: "Backlog",
      componentName: "Ingest",
      canvasKey: "intake",
      triggerName: "On Issue Label",
      appId: "app-refund-backlog",
    });
    expect(backlog?.artifacts[0]?.data).toMatchObject({
      name: "description.md",
      body: INGEST_DRAFT_WORK_ORDER.description,
    });
  });

  it("logs Sentry and Slack intake as other backlog sources", () => {
    const sentry = splitRunFixtureForWorkOrder(SENTRY_DRAFT_WORK_ORDER).phases[0];
    const slack = splitRunFixtureForWorkOrder(SLACK_DRAFT_WORK_ORDER).phases[0];

    expect(sentry).toMatchObject({
      name: "Backlog",
      componentName: "Sentry",
      canvasKey: "sentry",
      triggerName: "On Issue",
      appId: "app-refund-sentry",
    });
    expect(sentry?.artifacts[0]?.data).toMatchObject({ name: "description.md" });
    expect(slack).toMatchObject({
      name: "Backlog",
      componentName: "Slack",
      canvasKey: "slack",
      triggerName: "On Mention",
      appId: "app-refund-slack",
    });
    expect(slack?.artifacts[0]?.data).toMatchObject({ name: "description.md" });
  });

  it("keeps a GitHub issues intake in the Backlog column under its automation name", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        state: "STATE_DRAFT",
        createdBy: { automation: { appId: "app-github-issues", appName: "GitHub issues", nodeName: "On Issue" } },
        origin: { url: "https://github.com/acme/payments/issues/12", label: "acme/payments#12" },
      }),
      { demoArtifacts: false },
    );
    const backlog = fixture.phases[0];

    expect(backlog).toMatchObject({
      id: "backlog",
      name: "Backlog",
      componentName: "GitHub issues",
      appId: "app-github-issues",
      description: "Created this task from [acme/payments#12](https://github.com/acme/payments/issues/12).",
    });
  });

  it("records a person importing a GitHub issue as the Backlog creation stage", () => {
    const fixture = splitRunFixtureForWorkOrder(
      {
        ...DRAFT_WORK_ORDER,
        origin: { url: "https://github.com/acme/payments/issues/12", label: "acme/payments#12" },
      },
      { demoArtifacts: false },
    );
    const backlog = fixture.phases[0];

    expect(backlog).toMatchObject({
      id: "backlog",
      name: "Backlog",
      componentName: "Imported from GitHub",
      description:
        "Leonardo DiCaprio imported this task from [acme/payments#12](https://github.com/acme/payments/issues/12).",
    });
    expect(backlog?.appId).toBeUndefined();
    expect(backlog?.stream[0]?.componentName).toBe("Leonardo DiCaprio imported this task from acme/payments#12.");
  });

  it("still prompts a draft with no creator to start", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: OPEN_WORK_ORDER.title,
        description: OPEN_WORK_ORDER.description,
        state: "STATE_DRAFT",
      }),
    );
    const backlog = fixture.phases[0];

    expect(fixture.footerTone).toBe("draft");
    expect(backlog?.canvasKey).toBeNull();
    expect(backlog?.stream.map((line) => line.componentName)).toEqual(["A person created this task."]);
    expect(backlog?.artifacts[0]?.data).toMatchObject({
      name: "description.md",
      body: OPEN_WORK_ORDER.description,
    });
    expect(fixture.waitingNotes).toEqual([]);
    expect(fixture.footer.note?.headline).toBe("This task is ready to start");
    expect(fixture.footer.note?.text).toContain("Then click Start to send it to the line.");
    expect(fixture.footer.actions.map((action) => action.label)).toEqual(["Archive", "Start"]);
  });

  it("omits invented files and ledger pull requests for a live order", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_DONE_RECEIPTS_ORDER, { demoArtifacts: false });
    const names = fixture.phases.flatMap((phase) => outputNames(phase));

    expect(names).not.toContain("merge-screenshot.png");
    expect(names).not.toContain("closure.md");
    expect(names).not.toContain("plan.md");
    expect(names).not.toContain("#510");
    expect(names.some((name) => name.startsWith("feature/"))).toBe(false);
    expect(names.filter((name) => name !== "description.md")).toEqual([]);
  });

  it("uses the org member lookup for the owner avatar when one is supplied", () => {
    const resolveUser = createOrgUserDisplayLookup(
      new Map([
        [
          "user-1",
          {
            id: "user-1",
            name: "Ada Lovelace",
            initials: "AL",
            avatarUrl: "https://example.com/ada.png",
          },
        ],
      ]),
    );

    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Ship idempotent refund retries",
        state: "STATE_OPEN",
        assignees: [{ id: "user-1", name: "Ada Lovelace" }],
      }),
      { resolveUser },
    );

    expect(fixture.owner).toEqual({
      id: "user-1",
      name: "Ada Lovelace",
      initials: "AL",
      avatarUrl: "https://example.com/ada.png",
    });
  });

  it("falls back to initials when the owner is not in the org member lookup", () => {
    const resolveUser = createOrgUserDisplayLookup(new Map());

    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Ship idempotent refund retries",
        state: "STATE_OPEN",
        assignees: [{ id: "user-1", name: "Ada Lovelace" }],
      }),
      { resolveUser },
    );

    expect(fixture.owner).toEqual({
      id: "user-1",
      name: "Ada Lovelace",
      initials: "AL",
    });
  });
});

describe("line board work-order examples", () => {
  it("keeps a plan, a branch, and a pull request on the running GitHub implement card", () => {
    const fixture = splitRunFixtureForWorkOrder(RUNNING_WORK_ORDER);
    expect(fixture.phases.map((phase) => phase.id)).toEqual(["ingest", "analyze", "plan", "score", "implement-0"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "plan"))).toEqual(["plan.md"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "implement-0"))).toEqual(["feature/rf-103", "#503"]);
  });

  it("keeps ingest analysis, a branch, and a pull request on the approval implement card", () => {
    const fixture = splitRunFixtureForWorkOrder(APPROVAL_WORK_ORDER);
    expect(fixture.phases.map((phase) => phase.id)).toEqual(["ingest", "analyze", "plan", "score", "implement-0"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "plan"))).toEqual(["plan.md"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "implement-0"))).toEqual(["feature/rf-109", "#509"]);
  });

  it("keeps ingest analysis, a branch, and a pull request on the failed implement card", () => {
    const fixture = splitRunFixtureForWorkOrder(BOARD_IMPLEMENT_FAILED_ORDER);
    expect(fixture.phases.map((phase) => phase.id)).toEqual([
      "ingest",
      "analyze",
      "plan",
      "score",
      "implement-0",
      "done-closure",
    ]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "plan"))).toEqual(["plan.md"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "implement-0"))).toEqual(["feature/rf-106", "#506"]);
    expect(fixture.footerTone).toBe("failed");
    expect(fixture.footer.note).toEqual({
      headline: "This task is closed as failed",
      text: "Reopen this task to start the line again.",
    });
    expect(fixture.footer.actions.map((action) => action.label)).toEqual(["Send to backlog", "Reopen"]);
  });

  it("keeps the branch and pull request on implement for the verify enum card", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_ENUM_ORDER);
    expect(fixture.phases.map((phase) => phase.id)).toEqual([
      "ingest",
      "analyze",
      "plan",
      "score",
      "implement-0",
      "verify-1",
    ]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "plan"))).toEqual(["plan.md"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "implement-0"))).toEqual(["feature/rf-102", "#502"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "verify-1"))).toEqual([]);
    expect(fixture.phases.find((phase) => phase.id === "verify-1")?.checks?.map((check) => check.name)).toEqual([
      "Blast radius",
      "Code quality",
    ]);
  });

  it("keeps the ingest confidence check when later steps report their own checks", () => {
    const verify = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_ENUM_ORDER, { checks: VERIFY_STEP_CHECKS });
    const done = splitRunFixtureForWorkOrder(LINE_BOARD_DONE_RECEIPTS_ORDER, { checks: VERIFY_STEP_CHECKS });
    const failed = splitRunFixtureForWorkOrder(BOARD_IMPLEMENT_FAILED_ORDER, { checks: VERIFY_STEP_CHECKS });
    const running = splitRunFixtureForWorkOrder(RUNNING_WORK_ORDER, { checks: RUNNING_WORK_ORDER_CHECKS });

    expect(verify.checks.map((check) => check.name)).toEqual(["Confidence score", "Blast radius", "Code quality"]);
    expect(done.checks.map((check) => check.name)).toEqual(["Confidence score", "Blast radius", "Code quality"]);
    expect(failed.checks.map((check) => check.name)).toEqual(["Confidence score", "Blast radius", "Code quality"]);
    expect(running.checks.map((check) => check.name)).toEqual(["Confidence score", "Blast radius", "CI"]);
    expect(verify.checks[0]?.summary).toContain("fit for an agent");
    expect(running.checks.filter((check) => check.name === "Confidence score")).toHaveLength(1);
  });

  it("keeps PR #6812 on implement for the waiting verify card", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER);
    expect(fixture.phases.map((phase) => phase.id)).toEqual([
      "ingest",
      "analyze",
      "plan",
      "score",
      "implement-0",
      "verify-1",
    ]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "plan"))).toEqual(["plan.md"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "implement-0"))).toEqual([
      "feature/rf-104",
      "#6812",
    ]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "verify-1"))).toEqual([]);
    expect(fixture.phases.find((phase) => phase.id === "verify-1")?.checks?.map((check) => check.name)).toEqual([
      "Blast radius",
      "Code quality",
    ]);
    expect(fixture.waitingNotes[0]?.cta?.label).toBe("Review PR #6812");
  });

  it("shows a paused-fixes footer after automatic fixes pause", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER, {
      prFeedbackRuns: [
        {
          canvasId: "canvas-checks",
          pullRequestNumber: "6812",
          pullRequest: { id: "pr-6812" },
          description: "Automatic fixes paused after 3 attempts",
          kind: "fixes-paused",
          run: {
            id: "run-paused",
            canvasId: "canvas-checks",
            state: "STATE_FINISHED",
            result: "RESULT_FAILED",
            createdAt: "2026-08-26T12:00:00Z",
          },
        },
      ],
    });
    expect(fixture.footer.attentionCard).toBe(true);
    expect(fixture.footer.note?.headline).toBe("Automatic fixes did not succeed");
    expect(fixture.footer.note?.text).toContain("Continue fixes or review the pull request");
    expect(fixture.footer.note?.cta?.label).toBe("Review PR #6812");
    expect(fixture.waitingNotes[0]?.headline).toBe("Automatic fixes did not succeed");
    expect(fixture.footer.actions.map((action) => action.label)).toEqual(["Continue fixes", "Reject", "Approve"]);
    expect(fixture.footer.continueFixes).toEqual({ pullRequestId: "pr-6812", runId: "run-paused" });
  });

  it("offers Continue fixes only while automatic fixes are paused", () => {
    const run = (kind: "fixes-paused" | "addressing", state: "STATE_FINISHED" | "STATE_STARTED") => ({
      canvasId: "canvas-checks",
      pullRequestNumber: "6812",
      pullRequest: { id: "pr-6812" },
      kind,
      run: { id: "run-1", canvasId: "canvas-checks", state, createdAt: "2026-08-26T12:00:00Z" },
    });
    const paused = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER, {
      prFeedbackRuns: [run("fixes-paused", "STATE_FINISHED")],
    });
    const waiting = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER);
    const working = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER, {
      prFeedbackRuns: [run("addressing", "STATE_STARTED")],
    });

    expect(paused.footer.actions.map((action) => action.kind)).toContain("continue-fixes");
    expect(waiting.footer.actions.map((action) => action.kind)).not.toContain("continue-fixes");
    expect(waiting.footer.continueFixes).toBeUndefined();
    expect(working.footer.actions.map((action) => action.kind)).not.toContain("continue-fixes");
  });

  it("uses the written status note after automatic fixes pause", () => {
    const fixture = splitRunFixtureForWorkOrder(
      {
        ...LINE_BOARD_VERIFY_PR_REVIEW_ORDER,
        statusNotes: [
          {
            key: "pr-closure",
            kind: "info",
            headline: "Automatic fixes did not succeed",
            body: "SuperPlane paused automatic fixes after 3 attempts. Review the pull request and fix the remaining checks.",
            ctaLabel: "Review PR #6812",
            ctaUrl: "https://github.com/superplanehq/superplane/pull/6812",
          },
        ],
      },
      {
        prFeedbackRuns: [
          {
            canvasId: "canvas-checks",
            pullRequestNumber: "6812",
            description: "Automatic fixes paused after 3 attempts",
            kind: "fixes-paused",
            run: {
              id: "run-paused",
              canvasId: "canvas-checks",
              state: "STATE_FINISHED",
              result: "RESULT_FAILED",
              createdAt: "2026-08-26T12:00:00Z",
            },
          },
        ],
      },
    );
    expect(fixture.footer.note?.text).toContain("after 3 attempts");
    expect(fixture.footer.note?.cta?.label).toBe("Review PR #6812");
  });

  it("hides the waiting review footer while checks are still running", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER, {
      prFeedbackRuns: [
        {
          canvasId: "canvas-checks",
          pullRequestNumber: "6812",
          description: "Waiting for checks on a82fd91",
          kind: "checks-wait",
          run: {
            id: "run-checks",
            canvasId: "canvas-checks",
            state: "STATE_STARTED",
            createdAt: "2026-08-26T12:00:00Z",
          },
        },
      ],
    });
    expect(fixture.waitingNotes).toEqual([]);
    expect(fixture.footer.attentionCard).toBeUndefined();
    expect(fixture.footer.note).toBeUndefined();
    expect(fixture.phases.find((phase) => phase.id === "pr-feedback-run-checks")?.name).toBe(
      "Waiting for checks on a82fd91",
    );
  });

  it("hides the waiting review note while a PR feedback run is active", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER, {
      prFeedbackRuns: [
        {
          canvasId: "canvas-fb",
          pullRequestNumber: "6812",
          run: {
            id: "run-9",
            canvasId: "canvas-fb",
            state: "STATE_STARTED",
            createdAt: "2026-08-26T12:00:00Z",
          },
        },
      ],
    });
    expect(fixture.waitingNotes).toEqual([]);
    expect(fixture.footer.attentionCard).toBeUndefined();
    expect(fixture.footer.note?.headline).not.toBe("Addressing PR feedback");
    expect(fixture.waitingNotes.map((note) => note.headline)).not.toContain("Waiting for user review");
  });

  it("shows the Backlog analysis run as a log phase and opens it while it runs", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-analysis",
            canvasId: "canvas-backlog",
            state: "STATE_STARTED",
            createdAt: "2026-08-28T12:00:00Z",
            updatedAt: "2026-08-28T12:00:00Z",
          },
        },
      ],
    });

    const analysis = fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-draft-refunds");

    expect(analysis?.name).toBe("Analysis");
    expect(analysis?.status).toBe("running");
    expect(analysis?.componentName).toBe("Backlog");
    expect(analysis?.appId).toBe("canvas-backlog");
    expect(analysis?.runId).toBe("run-analysis");
    expect(analysis?.durationRunning).toBe(true);
    expect(fixture.openPhaseId).toBe("backlog-analysis-wo-draft-refunds");
    expect(fixture.footer.note?.headline).toBe("SuperPlane is currently analyzing this task");
    expect(fixture.footer.actions.map((action) => action.label)).toEqual(["Archive", "Start"]);
  });

  it("does not count pending analysis queue time as execution time", () => {
    const queuedAt = new Date(Date.now() - 2 * 60 * 1000).toISOString();
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-analysis",
            canvasId: "canvas-backlog",
            state: "STATE_PENDING",
            createdAt: queuedAt,
          },
        },
      ],
    });

    expect(fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-draft-refunds")).toMatchObject({
      status: "pending",
      duration: "<1s",
      durationRunning: false,
    });
  });

  it("shows spend, tokens, and model on the Analysis step when the run has usage", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-analysis",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-28T12:00:00Z",
            updatedAt: "2026-08-28T12:00:08Z",
            finishedAt: "2026-08-28T12:00:08Z",
            totalTokens: "1200",
            costCents: "18",
            models: ["anthropic/claude-sonnet-4-6"],
          },
        },
      ],
    });

    expect(fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-draft-refunds")).toMatchObject({
      costCents: "18",
      totalTokens: "1200",
      model: "anthropic/claude-sonnet-4-6",
    });
    expect(fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-draft-refunds")?.thinkingLevel).toBe(
      undefined,
    );
  });

  it("aggregates analysis usage across attempts without counting idle time", () => {
    const firstStartedAt = Date.now() - 3 * 60 * 60 * 1000;
    const firstFinishedAt = firstStartedAt + 10 * 60 * 1000 + 19 * 1000;
    const retryStartedAt = firstFinishedAt + 2 * 60 * 60 * 1000;
    const retryFinishedAt = retryStartedAt + 47 * 1000;
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      analysisRuns: [
        {
          canvasId: "canvas-backlog-first",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-failed",
            canvasId: "canvas-backlog-first",
            state: "STATE_FINISHED",
            result: "RESULT_FAILED",
            createdAt: new Date(firstStartedAt).toISOString(),
            finishedAt: new Date(firstFinishedAt).toISOString(),
            totalTokens: "329500",
            costCents: "71",
            models: ["anthropic/claude-opus-5"],
          },
        },
        {
          canvasId: "canvas-backlog-retry",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-passed",
            canvasId: "canvas-backlog-retry",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: new Date(retryStartedAt).toISOString(),
            finishedAt: new Date(retryFinishedAt).toISOString(),
            totalTokens: "34000",
            costCents: "19",
            models: ["anthropic/claude-opus-5", "openai/gpt-5"],
          },
        },
      ],
    });

    expect(fixture.phases.filter((phase) => phase.name === "Analysis")).toHaveLength(1);
    expect(fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-draft-refunds")).toMatchObject({
      appId: "canvas-backlog-retry",
      runId: "run-passed",
      status: "passed",
      startedAt: new Date(firstStartedAt).toISOString(),
      duration: "11m 6s",
      totalTokens: "363500",
      costCents: "90",
      model: "anthropic/claude-opus-5 · openai/gpt-5",
    });
  });

  it("shows a requested analysis completion as passed while the run stops", () => {
    const fixture = splitRunFixtureForWorkOrder(order({ state: "STATE_OPEN" }), {
      demoArtifacts: false,
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: "wo-1",
          run: {
            id: "run-analysis",
            canvasId: "canvas-backlog",
            state: "STATE_CANCELLING",
            result: "RESULT_PASSED",
            createdAt: "2026-08-28T12:00:00Z",
            updatedAt: "2026-08-28T12:00:05Z",
          },
        },
      ],
    });

    expect(fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-1")?.status).toBe("passed");
  });

  // A freshly created draft is known to be analyzing before its run appears in
  // the live run list. The optimistic flag keeps the popup in step with the board.
  it("shows the analyzing state from the pending flag before a run appears", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      analysisRuns: [],
      isAnalyzing: true,
    });

    expect(fixture.footer.note?.headline).toBe("SuperPlane is currently analyzing this task");
    expect(fixture.footer.actions.map((action) => action.label)).toEqual(["Archive", "Start"]);
    expect(fixture.footer.actions.map((action) => action.label)).not.toContain("Reject");
  });

  // Scoring runs on the task before a line plans it. The log must read
  // in that order: the intake that created the order, the score, then the plan.
  it("puts the Backlog analysis before the line steps", () => {
    const fixture = splitRunFixtureForWorkOrder(
      order({
        title: "Handle duplicate refunds on retry",
        state: "STATE_OPEN",
        createdBy: { automation: { appId: "app-github-issues-intake", appName: "GitHub issues" } },
        lineDispatches: [
          dispatch("STATE_ACTIVE", [
            { id: "e-plan", step: "Plan", stepIndex: 0, state: "STATE_STARTED", result: "RESULT_UNKNOWN" },
          ]),
        ],
      }),
      {
        demoArtifacts: false,
        analysisRuns: [
          {
            canvasId: "canvas-backlog",
            workOrderId: "wo-1",
            run: {
              id: "run-analysis",
              canvasId: "canvas-backlog",
              state: "STATE_FINISHED",
              result: "RESULT_PASSED",
              createdAt: "2026-08-28T12:00:00Z",
              finishedAt: "2026-08-28T12:00:20Z",
            },
          },
        ],
      },
    );

    expect(fixture.phases.map((phase) => phase.id)).toEqual(["backlog", "backlog-analysis-wo-1", "plan-0"]);
  });

  it("marks a cancelled analysis passed when a score and plan already exist", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      checks: [
        {
          id: "check-confidence",
          key: "confidence",
          name: "Confidence score",
          score: 4,
          maxScore: 5,
          format: "FORMAT_FRACTION",
          level: "LEVEL_POSITIVE",
        },
      ],
      artifacts: [
        {
          id: "art-spec",
          type: "TYPE_MARKDOWN",
          data: { name: "spec.md", body: "# Add breed\n\n## Executive summary\n\nAdd breed.\n" },
        },
      ],
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-analysis",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_CANCELLED",
            createdAt: "2026-08-28T12:00:00Z",
            finishedAt: "2026-08-28T12:02:00Z",
          },
        },
      ],
    });

    expect(fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-draft-refunds")?.status).toBe("passed");
  });

  it("keeps a cancelled analysis running when no score or plan exists", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-analysis",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_CANCELLED",
            createdAt: "2026-08-28T12:00:00Z",
            finishedAt: "2026-08-28T12:02:00Z",
          },
        },
      ],
    });

    expect(fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-draft-refunds")).toMatchObject({
      status: "running",
      duration: "2m",
      durationRunning: false,
    });
  });

  it("keeps a failed analysis failed when no score or plan exists", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-analysis",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_FAILED",
            createdAt: "2026-08-28T12:00:00Z",
            finishedAt: "2026-08-28T12:02:00Z",
          },
        },
      ],
    });

    expect(fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-draft-refunds")?.status).toBe("failed");
  });

  it("omits an older cancelled analysis when a newer analysis run exists", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-timeout",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_CANCELLED",
            createdAt: "2026-08-28T12:00:00Z",
            finishedAt: "2026-08-28T12:02:00Z",
          },
        },
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-new",
            canvasId: "canvas-backlog",
            state: "STATE_STARTED",
            createdAt: "2026-08-28T12:03:00Z",
            updatedAt: "2026-08-28T12:03:00Z",
          },
        },
      ],
    });

    const analyses = fixture.phases.filter((phase) => phase.name === "Analysis");
    expect(analyses).toHaveLength(1);
    expect(analyses[0]).toMatchObject({
      id: "backlog-analysis-wo-draft-refunds",
      runId: "run-new",
      status: "running",
      startedAt: "2026-08-28T12:00:00Z",
    });
  });

  it("shows a completed analysis and its running continuation as one running phase", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      checks: [
        {
          id: "check-confidence",
          key: "confidence",
          name: "Confidence score",
          score: 4,
          maxScore: 5,
          format: "FORMAT_FRACTION",
          level: "LEVEL_POSITIVE",
          runId: "run-complete",
        },
      ],
      artifacts: [
        {
          id: "art-spec",
          type: "TYPE_MARKDOWN",
          data: { name: "spec.md", body: "# Add breed\n\n## Executive summary\n\nAdd breed.\n" },
        },
      ],
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-complete",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_CANCELLED",
            createdAt: "2026-08-28T12:00:00Z",
            finishedAt: "2026-08-28T12:02:00Z",
          },
        },
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-new",
            canvasId: "canvas-backlog",
            state: "STATE_STARTED",
            createdAt: "2026-08-28T12:03:00Z",
            updatedAt: "2026-08-28T12:03:00Z",
          },
        },
      ],
    });

    expect(fixture.phases.filter((phase) => phase.name === "Analysis")).toHaveLength(1);
    expect(fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-draft-refunds")).toMatchObject({
      runId: "run-new",
      status: "running",
    });
  });

  it("omits a timed-out analysis after a later run delivers a score and plan", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      checks: [
        {
          id: "check-confidence",
          key: "confidence",
          name: "Confidence score",
          score: 4,
          maxScore: 5,
          format: "FORMAT_FRACTION",
          level: "LEVEL_POSITIVE",
          runId: "run-retry",
        },
      ],
      artifacts: [
        {
          id: "art-spec",
          type: "TYPE_MARKDOWN",
          data: { name: "spec.md", body: "# Add breed\n\n## Executive summary\n\nAdd breed.\n" },
        },
      ],
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-timeout",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_CANCELLED",
            createdAt: "2026-08-28T12:00:00Z",
            finishedAt: "2026-08-28T12:02:00Z",
          },
        },
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-retry",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-28T12:03:00Z",
            finishedAt: "2026-08-28T12:04:00Z",
          },
        },
      ],
    });

    expect(
      fixture.phases.filter((phase) => phase.name === "Analysis").map((phase) => [phase.runId, phase.status]),
    ).toEqual([["run-retry", "passed"]]);
  });

  it("shows an explicitly stopped analysis and its successful retry as one passed phase", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      checks: [
        {
          id: "check-confidence",
          key: "confidence",
          name: "Confidence score",
          score: 4,
          maxScore: 5,
          format: "FORMAT_FRACTION",
          level: "LEVEL_POSITIVE",
          runId: "run-retry",
        },
      ],
      artifacts: [
        {
          id: "art-spec",
          type: "TYPE_MARKDOWN",
          data: { name: "spec.md", body: "# Add breed\n\n## Executive summary\n\nAdd breed.\n" },
        },
      ],
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-stopped",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_CANCELLED",
            cancelledBy: { id: "user-1" },
            createdAt: "2026-08-28T12:00:00Z",
            finishedAt: "2026-08-28T12:02:00Z",
          },
        },
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-retry",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-28T12:03:00Z",
            finishedAt: "2026-08-28T12:04:00Z",
          },
        },
      ],
    });

    expect(fixture.phases.filter((phase) => phase.name === "Analysis")).toHaveLength(1);
    expect(fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-draft-refunds")).toMatchObject({
      runId: "run-retry",
      status: "passed",
    });
  });

  it("keeps an explicitly stopped analysis cancelled when no score or plan exists", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-stopped",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_CANCELLED",
            cancelledBy: { id: "user-1" },
            createdAt: "2026-08-28T12:00:00Z",
            finishedAt: "2026-08-28T12:02:00Z",
          },
        },
      ],
    });

    expect(fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-draft-refunds")?.status).toBe("cancelled");
  });

  it("shows a failed analysis and its retry as one running phase", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-crash",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_FAILED",
            createdAt: "2026-08-28T12:00:00Z",
            finishedAt: "2026-08-28T12:02:00Z",
          },
        },
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-new",
            canvasId: "canvas-backlog",
            state: "STATE_STARTED",
            createdAt: "2026-08-28T12:03:00Z",
            updatedAt: "2026-08-28T12:03:00Z",
          },
        },
      ],
    });

    expect(fixture.phases.filter((phase) => phase.name === "Analysis")).toHaveLength(1);
    expect(fixture.phases.find((phase) => phase.id === "backlog-analysis-wo-draft-refunds")).toMatchObject({
      runId: "run-new",
      status: "running",
    });
  });

  it("puts the reported score on the newest analysis phase", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      checks: [
        {
          id: "check-confidence",
          key: "confidence",
          name: "Confidence score",
          score: 4,
          maxScore: 5,
          format: "FORMAT_FRACTION",
          level: "LEVEL_POSITIVE",
        },
      ],
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-old",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-28T11:00:00Z",
            finishedAt: "2026-08-28T11:00:20Z",
          },
        },
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-new",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-28T12:00:00Z",
            finishedAt: "2026-08-28T12:00:20Z",
          },
        },
      ],
    });

    const analysis = fixture.phases.filter((phase) => phase.id.startsWith("backlog-analysis-"));

    expect(analysis.map((phase) => phase.runId)).toEqual(["run-new"]);
    expect(analysis[0].checks?.map((check) => check.name)).toEqual(["Confidence score"]);
    expect(fixture.openPhaseId).toBeUndefined();
    expect(fixture.footer.note?.headline).toBe("This task is ready to start");
    expect(fixture.footer.actions.map((action) => action.label)).toEqual(["Archive", "Start"]);
  });

  it("puts review scores on the analysis phase instead of leftover Confidence", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      checks: [
        {
          id: "check-confidence",
          key: "confidence",
          name: "Confidence score",
          score: 2,
          maxScore: 5,
          format: "FORMAT_FRACTION",
          level: "LEVEL_CAUTION",
        },
        {
          id: "check-clarity",
          key: "clarity",
          name: "Clarity score",
          score: 3,
          maxScore: 3,
          format: "FORMAT_FRACTION",
          level: "LEVEL_POSITIVE",
        },
        {
          id: "check-complexity",
          key: "complexity",
          name: "Complexity",
          score: 2,
          maxScore: 3,
          format: "FORMAT_FRACTION",
          level: "LEVEL_CAUTION",
        },
        {
          id: "check-verifiability",
          key: "verifiability",
          name: "Verifiability",
          score: 3,
          maxScore: 3,
          format: "FORMAT_FRACTION",
          level: "LEVEL_POSITIVE",
        },
      ],
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-review",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-28T12:00:00Z",
            finishedAt: "2026-08-28T12:00:20Z",
          },
        },
      ],
    });

    const analysis = fixture.phases.find((phase) => phase.id.startsWith("backlog-analysis-"));
    expect(analysis?.checks?.map((check) => check.name)).toEqual(["Clarity", "Complexity", "Verifiability"]);
  });

  it("keeps leftover Confidence until all three review scores exist", () => {
    const fixture = splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, {
      demoArtifacts: false,
      checks: [
        {
          id: "check-confidence",
          key: "confidence",
          name: "Confidence score",
          score: 2,
          maxScore: 5,
          format: "FORMAT_FRACTION",
          level: "LEVEL_CAUTION",
        },
        {
          id: "check-clarity",
          key: "clarity",
          name: "Clarity score",
          score: 3,
          maxScore: 3,
          format: "FORMAT_FRACTION",
          level: "LEVEL_POSITIVE",
        },
      ],
      analysisRuns: [
        {
          canvasId: "canvas-backlog",
          workOrderId: DRAFT_WORK_ORDER.id ?? "",
          run: {
            id: "run-partial",
            canvasId: "canvas-backlog",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-28T12:00:00Z",
            finishedAt: "2026-08-28T12:00:20Z",
          },
        },
      ],
    });

    const analysis = fixture.phases.find((phase) => phase.id.startsWith("backlog-analysis-"));
    expect(analysis?.checks?.map((check) => check.name)).toEqual(["Confidence score", "Clarity score"]);
  });

  it("appends matching PR feedback runs after line steps, oldest first", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER, {
      prFeedbackRuns: [
        {
          canvasId: "canvas-fb",
          handlerName: "Address PR feedback",
          pullRequestNumber: "6812",
          run: {
            id: "run-new",
            canvasId: "canvas-fb",
            state: "STATE_STARTED",
            createdAt: "2026-08-26T12:00:00Z",
            updatedAt: "2026-08-26T12:00:00Z",
          },
        },
        {
          canvasId: "canvas-fb",
          handlerName: "Address PR feedback",
          pullRequestNumber: "6812",
          run: {
            id: "run-old",
            canvasId: "canvas-fb",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-26T11:00:00Z",
            finishedAt: "2026-08-26T11:05:00Z",
          },
        },
      ],
    });
    const feedback = fixture.phases.filter((phase) => phase.id.startsWith("pr-feedback-"));

    expect(feedback.map((phase) => phase.id)).toEqual(["pr-feedback-run-old", "pr-feedback-run-new"]);
    expect(feedback[0]).toMatchObject({
      name: "Activity on PR #6812",
      status: "passed",
      appId: "canvas-fb",
      runId: "run-old",
      componentName: "Address PR feedback",
    });
    expect(feedback[1]).toMatchObject({
      name: "Activity on PR #6812",
      status: "running",
      appId: "canvas-fb",
      runId: "run-new",
    });
    expect(fixture.phases.at(-1)?.id).toBe("pr-feedback-run-new");
    expect(fixture.currentPhaseId).toBe("pr-feedback-run-new");
    expect(fixture.openPhaseId).toBe("pr-feedback-run-new");
  });

  it("puts the attempt count on the title", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER, {
      prFeedbackRuns: [
        {
          canvasId: "canvas-fb",
          title: "Fixing failed checks on 2e46445",
          description:
            "Failed checks\n· [ci/semaphoreci/push: CI](https://example.com/ci): The build failed on Semaphore 2.0.",
          attemptLabel: "· 1/3",
          run: {
            id: "run-repair",
            canvasId: "canvas-fb",
            state: "STATE_STARTED",
            createdAt: "2026-08-26T12:00:00Z",
          },
        },
      ],
    });
    expect(fixture.phases.find((phase) => phase.id === "pr-feedback-run-repair")).toMatchObject({
      name: "Fixing failed checks on 2e46445 · 1/3",
      description:
        "Failed checks\n· [ci/semaphoreci/push: CI](https://example.com/ci): The build failed on Semaphore 2.0.",
    });
  });

  it("uses the activity title and keeps its description", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER, {
      prFeedbackRuns: [
        {
          canvasId: "canvas-fb",
          handlerName: "Address PR feedback",
          pullRequestNumber: "6812",
          title: "Address **review** comment",
          description: "Please add [tests](https://example.com/tests).",
          costCents: "45",
          totalTokens: "1200",
          run: {
            id: "run-comment",
            canvasId: "canvas-fb",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-26T11:00:00Z",
            finishedAt: "2026-08-26T11:05:00Z",
          },
        },
      ],
    });
    expect(fixture.phases.find((phase) => phase.id === "pr-feedback-run-comment")).toMatchObject({
      name: "Address **review** comment",
      description: "Please add [tests](https://example.com/tests).",
      costCents: "45",
      totalTokens: "1200",
    });
  });

  it("keeps a queued activity title and marks it waiting", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER, {
      prFeedbackRuns: [
        {
          canvasId: "canvas-fb",
          title: "[@lucaspin](https://github.com/lucaspin) left a [review](https://example.com/review)",
          description: "Read the requested changes.",
          waitingForAccess: true,
          run: {
            id: "run-queued",
            canvasId: "canvas-fb",
            state: "STATE_STARTED",
            createdAt: "2026-08-26T12:00:00Z",
          },
        },
      ],
    });
    expect(fixture.phases.find((phase) => phase.id === "pr-feedback-run-queued")).toMatchObject({
      name: "[@lucaspin](https://github.com/lucaspin) left a [review](https://example.com/review)",
      description: "Read the requested changes.",
      status: "waiting",
      pullRequestActivity: { waitingForAccess: true },
    });
  });

  it("falls back to a generic activity name when a PR run has no description", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER, {
      prFeedbackRuns: [
        {
          canvasId: "canvas-fb",
          pullRequestNumber: "6812",
          run: {
            id: "run-no-description",
            canvasId: "canvas-fb",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-26T11:00:00Z",
          },
        },
        {
          canvasId: "canvas-fb",
          run: {
            id: "run-no-description-no-number",
            canvasId: "canvas-fb",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-26T11:05:00Z",
          },
        },
      ],
    });

    expect(fixture.phases.find((phase) => phase.id === "pr-feedback-run-no-description")).toMatchObject({
      name: "Activity on PR #6812",
    });
    expect(fixture.phases.find((phase) => phase.id === "pr-feedback-run-no-description-no-number")).toMatchObject({
      name: "Activity on PR",
    });
  });

  it("leaves line-step current phase when PR feedback runs already finished", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER, {
      prFeedbackRuns: [
        {
          canvasId: "canvas-fb",
          pullRequestNumber: "6812",
          run: {
            id: "run-done",
            canvasId: "canvas-fb",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-26T11:00:00Z",
          },
        },
      ],
    });

    expect(fixture.phases.some((phase) => phase.id === "pr-feedback-run-done")).toBe(true);
    expect(fixture.currentPhaseId).not.toMatch(/^pr-feedback-/);
    expect(fixture.openPhaseId).toBeUndefined();
    expect(fixture.waitingNotes.map((note) => note.headline)).toEqual(["Waiting for user review"]);
    expect(fixture.footer.attentionCard).toBe(true);
  });

  it("uses the canvas run span for a column-app check card", () => {
    const fixture = splitRunFixtureForWorkOrder(
      {
        ...OPEN_WORK_ORDER,
        pullRequests: [
          {
            number: "12",
            runs: [
              {
                run: {
                  id: "run-merge",
                  canvasId: "app-merge",
                  state: "STATE_FINISHED",
                  result: "RESULT_PASSED",
                  createdAt: "2026-08-26T11:00:00Z",
                  finishedAt: "2026-08-26T11:04:00Z",
                },
              },
            ],
          },
        ],
      },
      {
        demoArtifacts: false,
        checks: [
          {
            id: "check-merge",
            key: "merge-confidence",
            name: "Merge confidence",
            score: 4,
            maxScore: 5,
            level: "LEVEL_POSITIVE",
            automation: { appId: "app-merge", appName: "Merge confidence" },
            runId: "run-merge",
            updatedAt: "2026-08-26T11:04:00Z",
          },
        ],
        columnApps: [{ id: "app-merge", name: "Merge confidence", columnKey: "verify" }],
      },
    );

    expect(fixture.phases.find((phase) => phase.id === "column-app-run-merge")?.duration).toBe("4m");
  });

  it("does not use check update times as a column-app duration", () => {
    const fixture = splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, {
      demoArtifacts: false,
      checks: [
        {
          id: "check-merge-risk",
          key: "merge-risk",
          name: "Blast radius",
          score: 4,
          maxScore: 5,
          level: "LEVEL_POSITIVE",
          automation: { appId: "app-merge", appName: "Merge confidence" },
          runId: "run-merge",
          updatedAt: "2026-08-26T11:10:00Z",
        },
        {
          id: "check-merge-diff",
          key: "merge-diff",
          name: "Diff size",
          score: 1,
          maxScore: 5,
          level: "LEVEL_POSITIVE",
          automation: { appId: "app-merge", appName: "Merge confidence" },
          runId: "run-merge",
          updatedAt: "2026-08-26T11:04:00Z",
        },
      ],
      columnApps: [{ id: "app-merge", name: "Merge confidence", columnKey: "verify" }],
    });

    expect(fixture.phases.find((phase) => phase.id === "column-app-run-merge")?.duration).toBe("");
  });

  it("uses a described canvas run when the pull request has no linked run", () => {
    const fixture = splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, {
      demoArtifacts: false,
      checks: [mergeConfidenceCheck()],
      columnApps: [{ id: "app-merge", name: "Merge confidence", columnKey: "verify" }],
      columnAppRuns: {
        runsById: new Map([
          [
            "run-merge",
            {
              id: "run-merge",
              canvasId: "app-merge",
              state: "STATE_FINISHED",
              result: "RESULT_PASSED",
              createdAt: "2026-08-26T11:00:00Z",
              finishedAt: "2026-08-26T11:18:08Z",
              totalTokens: "46200",
              costCents: "45",
              models: ["anthropic/claude-sonnet-4-6"],
            },
          ],
        ]),
        loadingIds: new Set(),
      },
    });

    expect(fixture.phases.find((phase) => phase.id === "column-app-run-merge")).toMatchObject({
      duration: "18m 8s",
      costCents: "45",
      totalTokens: "46200",
      model: "anthropic/claude-sonnet-4-6",
    });
  });

  it("leaves column-app duration blank while the canvas run lookup is loading", () => {
    const fixture = splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, {
      demoArtifacts: false,
      checks: [mergeConfidenceCheck()],
      columnApps: [{ id: "app-merge", name: "Merge confidence", columnKey: "verify" }],
      columnAppRuns: {
        runsById: new Map(),
        loadingIds: new Set(["run-merge"]),
      },
    });

    expect(fixture.phases.find((phase) => phase.id === "column-app-run-merge")?.duration).toBe("");
  });

  it("omits a zero dollar amount on a column-app check card", () => {
    const fixture = splitRunFixtureForWorkOrder(OPEN_WORK_ORDER, {
      demoArtifacts: false,
      checks: [mergeConfidenceCheck()],
      columnApps: [{ id: "app-merge", name: "Merge confidence", columnKey: "verify" }],
      columnAppRuns: {
        runsById: new Map([
          [
            "run-merge",
            {
              id: "run-merge",
              canvasId: "app-merge",
              state: "STATE_FINISHED",
              result: "RESULT_PASSED",
              createdAt: "2026-08-26T11:00:00Z",
              finishedAt: "2026-08-26T11:04:00Z",
              totalTokens: "1200",
              costCents: "0",
              models: ["anthropic/claude-sonnet-4-6"],
            },
          ],
        ]),
        loadingIds: new Set(),
      },
    });
    const phase = fixture.phases.find((entry) => entry.id === "column-app-run-merge");

    expect(phase?.costCents).toBeUndefined();
    expect(phase?.totalTokens).toBe("1200");
    expect(phase?.model).toBe("anthropic/claude-sonnet-4-6");
  });

  it("shows the model from the linked pull request without describing the run", () => {
    const fixture = splitRunFixtureForWorkOrder(
      {
        ...OPEN_WORK_ORDER,
        pullRequests: [
          {
            number: "12",
            runs: [
              {
                totalTokens: "46200",
                costCents: "45",
                models: ["anthropic/claude-sonnet-4-6"],
                run: {
                  id: "run-merge",
                  canvasId: "app-merge",
                  state: "STATE_FINISHED",
                  result: "RESULT_PASSED",
                  createdAt: "2026-08-26T11:00:00Z",
                  finishedAt: "2026-08-26T11:18:08Z",
                },
              },
            ],
          },
        ],
      },
      {
        demoArtifacts: false,
        checks: [mergeConfidenceCheck()],
        columnApps: [{ id: "app-merge", name: "Merge confidence", columnKey: "verify" }],
      },
    );

    expect(fixture.phases.find((phase) => phase.id === "column-app-run-merge")).toMatchObject({
      duration: "18m 8s",
      costCents: "45",
      totalTokens: "46200",
      model: "anthropic/claude-sonnet-4-6",
    });
  });

  it("does not describe a column-app check run that the pull request already links", () => {
    const checks = [mergeConfidenceCheck(), { ...mergeConfidenceCheck(), id: "check-missing", runId: "run-missing" }];
    const columnApps = [{ id: "app-merge", name: "Merge confidence", columnKey: "verify" }];
    const pullRequests = [
      {
        runs: [{ run: { id: "run-merge" } }],
      },
    ];

    expect(columnAppCheckRunsToDescribe(columnApps, checks, pullRequests)).toEqual([
      { appId: "app-merge", runId: "run-missing" },
    ]);
  });

  it("keeps a column-app check card live while the canvas run continues", () => {
    const createdAt = new Date(Date.now() - 60 * 60 * 1000).toISOString();
    const updatedAt = new Date(Date.now() - 59 * 60 * 1000).toISOString();
    const fixture = splitRunFixtureForWorkOrder(
      {
        ...OPEN_WORK_ORDER,
        pullRequests: [
          {
            number: "12",
            runs: [
              {
                run: {
                  id: "run-merge",
                  canvasId: "app-merge",
                  state: "STATE_STARTED",
                  createdAt,
                  updatedAt,
                },
              },
            ],
          },
        ],
      },
      {
        demoArtifacts: false,
        checks: [
          {
            id: "check-merge",
            key: "merge-confidence",
            name: "Merge confidence",
            score: 4,
            maxScore: 5,
            level: "LEVEL_POSITIVE",
            automation: { appId: "app-merge", appName: "Merge confidence" },
            runId: "run-merge",
            updatedAt,
          },
        ],
        columnApps: [{ id: "app-merge", name: "Merge confidence", columnKey: "verify" }],
      },
    );
    const phase = fixture.phases.find((entry) => entry.id === "column-app-run-merge");

    expect(phase).toMatchObject({ status: "running", durationRunning: true });
    expect(phase?.duration).not.toBe("1m");
  });

  it("uses the canvas run span for PR feedback phase duration", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_VERIFY_PR_REVIEW_ORDER, {
      prFeedbackRuns: [
        {
          canvasId: "canvas-fb",
          pullRequestNumber: "6812",
          run: {
            id: "run-span",
            canvasId: "canvas-fb",
            state: "STATE_FINISHED",
            result: "RESULT_PASSED",
            createdAt: "2026-08-26T11:00:00Z",
            finishedAt: "2026-08-26T11:05:00Z",
          },
        },
      ],
    });

    expect(fixture.phases.find((phase) => phase.id === "pr-feedback-run-span")?.duration).toBe("5m");
  });

  it("keeps ingest analysis and the merged receipts pull request on the done card", () => {
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_DONE_RECEIPTS_ORDER);
    expect(fixture.phases.map((phase) => phase.id)).toEqual([
      "ingest",
      "analyze",
      "plan",
      "score",
      "implement-0",
      "verify-1",
      "done-2",
      "done-closure",
    ]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "plan"))).toEqual(["plan.md"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "implement-0"))).toEqual(["feature/rf-88", "#510"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "verify-1"))).toEqual([]);
    expect(fixture.phases.find((phase) => phase.id === "verify-1")?.checks?.map((check) => check.name)).toEqual([
      "Blast radius",
      "Code quality",
    ]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "done-2"))).toEqual(["#510"]);
  });

  it("names the person who marked a completed task successful", () => {
    const actor = { id: "user-1", name: "Alex", initials: "A", avatarUrl: "https://example.com/alex.png" };
    const fixture = splitRunFixtureForWorkOrder(LINE_BOARD_DONE_RECEIPTS_ORDER, { closer: { actor } });

    expect(fixture.footer.note).toMatchObject({
      headline: "marked this task as successful",
      text: "The work is done. The result met the goal.",
      actor,
    });
    const closure = fixture.phases.find((phase) => phase.id === "done-closure");
    expect(closure).toMatchObject({ name: "Done", componentName: "Completed", status: "passed" });
    expect(closure?.description).toBe("Alex marked this task as successful.");
  });

  it("says the Completed card is resolved because the person merged the pull request", () => {
    const fixture = splitRunFixtureForWorkOrder(
      {
        ...LINE_BOARD_DONE_RECEIPTS_ORDER,
        pullRequests: [
          {
            number: "510",
            title: LINE_BOARD_DONE_RECEIPTS_ORDER.title,
            url: "https://github.com/example/ledger/pull/510",
            state: "STATE_MERGED",
          },
        ],
      },
      { closer: { automationName: "Alex", automationHref: "https://github.com/alex" } },
    );

    expect(fixture.phases.find((phase) => phase.id === "done-closure")?.description).toBe(
      "Resolved because [Alex](https://github.com/alex) merged [#510 Send refund receipts after provider confirm](https://github.com/example/ledger/pull/510).",
    );
  });

  it("keeps ingest analysis and a rejected pull request on the rejected done card", () => {
    const fixture = splitRunFixtureForWorkOrder(BOARD_DONE_REJECTED_ORDER);
    expect(fixture.phases.map((phase) => phase.id)).toEqual([
      "ingest",
      "analyze",
      "plan",
      "score",
      "implement-0",
      "verify-1",
      "done-2",
      "done-closure",
    ]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "plan"))).toEqual(["plan.md"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "implement-0"))).toEqual(["feature/rf-112", "#512"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "verify-1"))).toEqual([]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "done-2"))).toEqual(["#512"]);
    expect(fixture.phases.find((phase) => phase.id === "done-2")?.stream[0]?.pullRequest).toMatchObject({
      state: "STATE_CLOSED",
    });
    expect(fixture.footer.note).toEqual({
      headline: "This task did not succeed",
      text: "The work is done. The result did not meet the goal.",
    });
    expect(fixture.footer.actions).toEqual([
      { id: "send-to-backlog", kind: "send-to-backlog", label: "Send to backlog", emphasis: "quiet" },
      { id: "reopen", kind: "reopen", label: "Reopen", emphasis: "primary" },
    ]);
  });

  it("keeps ingest analysis and a cancel note on the canceled done card", () => {
    const fixture = splitRunFixtureForWorkOrder(BOARD_DONE_CANCELED_ORDER);
    expect(fixture.phases.map((phase) => phase.id)).toEqual([
      "ingest",
      "analyze",
      "plan",
      "score",
      "implement-0",
      "verify-1",
      "done-2",
      "done-closure",
    ]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "plan"))).toEqual(["plan.md"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "implement-0"))).toEqual(["feature/rf-113", "#513"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "done-2"))).toEqual(["notes.md"]);
  });

  it("keeps a completed notify log on the extra implement card", () => {
    const fixture = splitRunFixtureForWorkOrder(BOARD_IMPLEMENT_NOTIFY_ORDER);
    expect(fixture.title).toBe("Notify on status change after a reopen");
    expect(fixture.lineStatus).toBe("passed");
    expect(fixture.currentPhaseId).toBe("pr-creation-2");
    expect(fixture.openPhaseId).toBe("pr-creation-2");
    expect(fixture.footerTone).toBe("done");
    expect(fixture.footer.run).toEqual({
      appId: "app-refund-implementer",
      runId: LINE_RUN_IMPLEMENT_NOTIFY_ID,
    });
    expect(fixture.phases.find((phase) => phase.id === "implementation-1")?.appId).toBe("app-refund-implementer");
    expect(fixture.phases.find((phase) => phase.id === "implementation-1")?.runId).toBe(LINE_RUN_IMPLEMENT_NOTIFY_ID);
    expect(fixture.footer.sentence).toBe("Task completed successfully.");
    expect(fixture.footer.actions).toEqual([]);
    expect(
      fixture.phases.map((phase) => [phase.id, phase.name, phase.componentName, phase.status, phase.duration]),
    ).toEqual([
      ["backlog", "Backlog", "Created manually", "passed", "2s"],
      ["implementation-1", "Implement", "Implementation", "passed", "23m 56s"],
      ["pr-creation-2", "PR Creation", "PR Creation", "passed", "1m 23s"],
      ["ci-loop-3", "Verify", "Risk Assessment", "passed", "10m 12s"],
      ["risk-assessment-4", "Verify", "Risk Assessment", "passed", "29s"],
      [
        "ui-preview-storybook-coverage-5",
        "UI Preview & Storybook Coverage",
        "UI Preview & Storybook Coverage",
        "passed",
        "1m 26s",
      ],
    ]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "backlog"))).toEqual(["description.md"]);
    expect(outputNames(fixture.phases.find((phase) => phase.id === "implementation-1"))).toEqual([
      "fix/bug-not-getting-notified-for-status-change-when-re-1787246840-4193b6d9",
    ]);
    const prStream = fixture.phases.find((phase) => phase.id === "pr-creation-2")?.stream ?? [];
    expect(prStream.map((line) => [line.at, line.componentType, line.componentName, line.action])).toEqual([
      ["19:51:16", "On Run", "Create", "triggered"],
      ["19:51:16", "Filter", "PR does not exist?", "passed"],
      ["19:51:17", "Run Claude Code", "Generate PR title and description", "passed"],
      ["19:52:37", "github.createPullRequest", "Create Draft Pull Request", "passed"],
      ["19:52:38", "github.addIssueLabel", "Add Label to Pull Request", "passed"],
      ["19:52:39", "Add Pull Request", "Attach PR to Task", "passed"],
    ]);
    expect(prStream.find((line) => line.componentName === "Attach PR to Task")?.pullRequest).toMatchObject({
      number: "6837",
      state: "STATE_MERGED",
      url: "https://github.com/superplanehq/superplane/pull/6837",
    });
    const verifyStream = fixture.phases.find((phase) => phase.id === "ci-loop-3")?.stream ?? [];
    expect(verifyStream.map((line) => [line.at, line.componentType, line.componentName, line.action])).toEqual([
      ["19:52:40", "On Run", "CI verification", "triggered"],
      ["20:02:50", "Report Task Check", "Report CI Check", "passed"],
      ["20:02:50", "github.markPullRequestReadyForReview", "Mark Pull Request Ready", "passed"],
      ["19:52:40", "loop", "loop", "passed"],
      ["19:52:40", "semaphore.runWorkflow", "Run Semaphore CI", "passed"],
    ]);
    const previewStream = fixture.phases.find((phase) => phase.id === "ui-preview-storybook-coverage-5")?.stream ?? [];
    expect(previewStream.map((line) => [line.at, line.componentType, line.componentName, line.action])).toEqual([
      ["20:03:22", "On Run", "Start", "triggered"],
      ["20:03:22", "Run Bash", "Detect UI Changes", "passed"],
      ["20:03:23", "If", "Has UI changes?", "passed"],
      ["20:03:23", "Run Claude Code", "Assess Storybook Coverage", "passed"],
      ["20:03:57", "Run JavaScript", "Format Coverage Review", "passed"],
      ["20:03:23", "Run Bash", "Deploy Storybook", "passed"],
      ["20:03:58", "Report Task Check", "Report Coverage Check", "passed"],
      ["20:04:46", "github.updatePullRequest", "Update PR with preview links", "passed"],
    ]);
  });
});
