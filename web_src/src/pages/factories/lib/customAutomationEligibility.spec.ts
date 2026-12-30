import { describe, expect, it } from "bun:test";

import {
  SPLIT_RUN_RUNNING,
  type SplitRunFixture,
  type SplitRunPhase,
} from "../pages/work-order-split-run/splitRunMocks";
import { eligibleColumnAutomations } from "./customAutomationEligibility";

const automation = { id: "qa-manual", name: "QA", columnKey: "custom-qa" } as const;
const fixture: SplitRunFixture = {
  ...SPLIT_RUN_RUNNING,
  currentStageKey: automation.columnKey,
  manualStageAppIds: [automation.id],
  phases: [],
};

function phase(status: SplitRunPhase["status"], overrides: Partial<SplitRunPhase> = {}): SplitRunPhase {
  return {
    id: status,
    name: automation.name,
    status,
    duration: "1s",
    componentName: automation.name,
    artifacts: [],
    stream: [],
    canvasSteps: [],
    appId: automation.id,
    columnKey: automation.columnKey,
    ...overrides,
  };
}

describe("eligibleColumnAutomations custom-stage fixture fallback", () => {
  it.each([
    { reason: "the requested column differs", columnId: "custom-other", overrides: {} },
    { reason: "the current stage differs", overrides: { currentStageKey: "custom-other" } },
    { reason: "the manual app list is absent", overrides: { manualStageAppIds: undefined } },
    { reason: "the automation is not a manual app", overrides: { manualStageAppIds: ["other-app"] } },
    { reason: "the automation is queued", overrides: { queuedStageAppId: automation.id } },
  ])("excludes the automation when $reason", ({ columnId = automation.columnKey, overrides }) => {
    expect(eligibleColumnAutomations([automation], columnId, { ...fixture, ...overrides })).toEqual([]);
  });

  it.each([
    [undefined, true],
    ["failed", true],
    ["cancelled", true],
    ["passed", false],
    ["running", false],
    ["pending", false],
    ["waiting", false],
  ] as const)("uses the latest matching status %s (eligible: %s)", (status, eligible) => {
    const phases = status ? [phase(status)] : [];
    expect(eligibleColumnAutomations([automation], automation.columnKey, { ...fixture, phases })).toEqual(
      eligible ? [automation] : [],
    );
  });

  it.each([
    ["passed", "failed", true],
    ["failed", "passed", false],
  ] as const)("ignores attached history with status %s after a %s run", (history, current, eligible) => {
    const phases = [phase(current), phase(history, { attachedRun: true, historyRun: true })];
    expect(eligibleColumnAutomations([automation], automation.columnKey, { ...fixture, phases })).toEqual(
      eligible ? [automation] : [],
    );
  });

  it("uses the last matching phase in array order without reordering the phases", () => {
    const now = Date.now();
    const phases = [
      phase("passed", { id: "first-match", startedAt: new Date(now).toISOString() }),
      phase("failed", { id: "last-match", startedAt: new Date(now - 1000).toISOString() }),
      phase("passed", { id: "other-app", appId: "other-app" }),
      phase("passed", { id: "other-column", columnKey: "custom-other" }),
    ];

    expect(eligibleColumnAutomations([automation], automation.columnKey, { ...fixture, phases })).toEqual([automation]);
    expect(phases.map(({ id }) => id)).toEqual(["first-match", "last-match", "other-app", "other-column"]);
  });
});
