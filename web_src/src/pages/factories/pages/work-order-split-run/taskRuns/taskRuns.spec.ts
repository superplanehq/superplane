import { describe, expect, it } from "bun:test";

import type { FactoriesFactoryStageRun } from "@/api-client";

import type { SplitRunPhase } from "../splitRunMocks";
import { chatRunPlacement, phasesWithoutTaskRuns, placedTaskRuns } from "./taskRuns";

const start = Date.now() - 60 * 60 * 1000;

function runAt(id: string, offsetMs: number): FactoriesFactoryStageRun {
  return { run: { id, createdAt: new Date(start + offsetMs).toISOString() } };
}

const messages = [
  { id: "first", createdAtMs: start + 10_000 },
  { id: "untimed" },
  { id: "second", createdAtMs: start + 20_000 },
];

function runIds(runs: FactoriesFactoryStageRun[] | undefined) {
  return (runs ?? []).map((run) => run.run?.id);
}

describe("chatRunPlacement", () => {
  it("places each run after the last message sent before it started", () => {
    const placement = chatRunPlacement(
      [runAt("early", 5_000), runAt("between", 15_000), runAt("late", 25_000)],
      messages,
    );

    expect(runIds(placement.beforeMessages)).toEqual(["early"]);
    expect(runIds(placement.afterMessage.get("first"))).toEqual(["between"]);
    expect(placement.afterMessage.has("untimed")).toBe(false);
    expect(runIds(placement.trailing)).toEqual(["late"]);
  });

  it("places runs right after the request when no message has a time", () => {
    const placement = chatRunPlacement([runAt("only", 5_000)], [{ id: "untimed" }]);

    expect(runIds(placement.beforeMessages)).toEqual(["only"]);
    expect(runIds(placement.trailing)).toEqual([]);
  });

  it("puts a run without a start time at the bottom", () => {
    const placement = chatRunPlacement([{ run: { id: "unknown" } }], messages);

    expect(runIds(placement.trailing)).toEqual(["unknown"]);
  });
});

describe("placedTaskRuns", () => {
  it("keeps the card of a run whose stage is no longer on the line", () => {
    const runs: FactoriesFactoryStageRun[] = [
      { stageKey: "review", run: { id: "current" } },
      { stageKey: "removed-stage", run: { id: "earlier" } },
    ];
    const phases = [
      { id: "attached-current", runId: "current", attachedRun: true },
      { id: "attached-earlier", runId: "earlier", attachedRun: true },
    ] as SplitRunPhase[];

    const placed = placedTaskRuns(runs, ["backlog", "review", "done"]);

    expect(runIds(placed)).toEqual(["current"]);
    expect(phasesWithoutTaskRuns(phases, placed).map((phase) => phase.id)).toEqual(["attached-earlier"]);
  });
});
