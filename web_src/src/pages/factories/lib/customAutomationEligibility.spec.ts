import { describe, expect, it } from "bun:test";

import type { FactoriesWorkOrderExecution, FactoriesWorkOrderLineDispatch } from "@/api-client";
import type { ManualCustomAutomation } from "./customAutomation";
import { eligibleTaskAutomations } from "./customAutomationEligibility";

const automations: ManualCustomAutomation[] = [
  { id: "implement-check", name: "Check implementation", columnKey: "implement" },
  { id: "verify-check", name: "Check pull request", columnKey: "verify" },
];

const finishedStepZero: FactoriesWorkOrderExecution = {
  state: "STATE_FINISHED",
  result: "RESULT_PASSED",
  stepIndex: 0,
};
const finishedStepOne = { ...finishedStepZero, stepIndex: 1 };

const cases: { name: string; dispatch: FactoriesWorkOrderLineDispatch; expectedIds: string[] }[] = [
  {
    name: "includes Implement for a queue item at step zero",
    dispatch: { queueItem: { stepIndex: 0 } },
    expectedIds: ["implement-check"],
  },
  {
    name: "defaults a missing queue index to zero and prefers the queue over executions",
    dispatch: {
      queueItem: { id: "queued" },
      stepExecutions: [{ state: "STATE_STARTED", stepIndex: 1 }, finishedStepOne],
    },
    expectedIds: ["implement-check"],
  },
  {
    name: "prefers the last active entry over newer active and finished executions",
    dispatch: {
      stepExecutions: [
        { state: "STATE_STARTED", stepIndex: 1, createdAt: "2026-01-01T00:00:02Z" },
        { state: "STATE_PENDING", stepIndex: 0, createdAt: "2026-01-01T00:00:01Z" },
        finishedStepOne,
      ],
    },
    expectedIds: ["implement-check"],
  },
  {
    name: "includes Implement for a finished step-zero execution outside Verify",
    dispatch: { stepExecutions: [finishedStepZero] },
    expectedIds: ["implement-check"],
  },
  {
    name: "excludes Implement when the furthest finished execution is past step zero",
    dispatch: { stepExecutions: [finishedStepOne, finishedStepZero] },
    expectedIds: [],
  },
  {
    name: "includes only Verify for a task in Verify with a finished step-zero execution",
    dispatch: { currentStageKey: "verify", stepExecutions: [finishedStepZero] },
    expectedIds: ["verify-check"],
  },
  {
    name: "excludes Implement when there is no execution or queue item",
    dispatch: {},
    expectedIds: [],
  },
];

describe("eligibleTaskAutomations", () => {
  it.each(cases)("$name", ({ dispatch, expectedIds }) => {
    const eligible = eligibleTaskAutomations(automations, {
      state: "STATE_OPEN",
      lineDispatches: [{ currentStageKey: "implement", ...dispatch }],
      pullRequests: [{ state: "STATE_OPEN" }],
    });

    expect(eligible.map((automation) => automation.id)).toEqual(expectedIds);
  });
});
