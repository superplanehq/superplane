import { describe, expect, it } from "bun:test";
import { UNASSIGNED_FILTER_VALUE } from "../../lib/workOrderListModel";
import { reportForPeriod, type MetricsSnapshot } from "./metricsReport";
import { deliveryMetrics } from "./deliveryMetrics";
import { spendBreakdown } from "./spendBreakdown";
import { modelRanks, taskRanks } from "./spendRanks";

const asOf = "2026-11-30";
const run = { automation: "Audit", finishedAt: asOf + "T23:59:00Z", modelCents: 50, computeCents: 10 };
const snapshot: MetricsSnapshot = {
  asOf,
  tasks: [
    {
      id: "1",
      title: "Patch library",
      owner: { id: "alex", name: "Alex" },
      labels: ["Security", "Dependencies"],
      createdAt: "2026-11-23T16:00:00Z",
      startedAt: "2026-11-23T23:00:00Z",
      completedAt: "2026-11-24T01:00:00Z",
    },
    {
      id: "2",
      title: "Update policy",
      owner: { id: "jamie", name: "Jamie" },
      labels: ["Security"],
      createdAt: run.finishedAt,
      completedAt: run.finishedAt,
    },
    { id: "3", title: "Fix tests", labels: ["Tests"], createdAt: run.finishedAt, startedAt: run.finishedAt },
  ],
  runs: [
    { ...run, id: "retry", taskId: "1", failure: "Timeout" },
    { ...run, id: "finished", taskId: "1" },
    { ...run, id: "unlinked", summary: "No findings" },
    { ...run, id: "other", taskId: "3" },
  ],
};

describe("workspace metrics", () => {
  it("counts affected tasks once and charges only failed attempts, including standalone failures", () => {
    const data = {
      ...snapshot,
      runs: [
        { ...run, id: "a", taskId: "1", failure: "Timeout" },
        { ...run, id: "b", taskId: "1", failure: "Timeout" },
        { ...run, id: "c", taskId: "1" },
        { ...run, id: "d", failure: "Connection error" },
      ],
    };
    const report = reportForPeriod(data, 7);
    expect(report).toMatchObject({ affectedTasks: 1, failedSpend: 180, successRate: 0.25 });
    expect(report.days[0].successRate).toBeNull();
    expect(report.days[6]).toMatchObject({ affectedTasks: 1, failedSpend: 180, successRate: 0.25 });
    const scoped = reportForPeriod(data, 7, { labels: ["Security"] });
    expect(scoped.failedSpend).toBe(120);
    expect(scoped.successRate).toBeCloseTo(1 / 3);
  });

  it("times every closed outcome from creation and keeps delivery timing separate", () => {
    const task = snapshot.tasks[0];
    const unfinished = { ...task, completedAt: undefined };
    const data = {
      ...snapshot,
      tasks: [
        { ...task, runningMinutes: 10 },
        { ...unfinished, id: "rejected", rejectedAt: task.completedAt, runningMinutes: 20 },
        { ...unfinished, id: "failed", failedAt: task.completedAt, runningMinutes: 30 },
        {
          ...unfinished,
          id: "archived",
          startedAt: undefined,
          archivedAt: "2026-11-25T01:00:00Z",
          runningMinutes: 2100,
        },
        { ...task, id: "unknown" },
        { ...unfinished, id: "open", runningMinutes: 5 },
      ],
    };
    const report = reportForPeriod(data, 7);
    expect(report).toMatchObject({ healthSampleSize: 4, waiting: 515, running: 25, medianMinutes: 120 });
    expect(report.days[0]).toMatchObject({ waiting: 520, running: 20, completed: 2 });
    expect(report.days[1]).toMatchObject({ waiting: 0, running: 1980, completed: 0 });
    expect(report.days[2].waiting).toBeNull();
  });

  it("uses dated review and reopen evidence, and separates imported PRs from workspace output", () => {
    const startedAt = "2026-11-24T08:00:00Z";
    const completedAt = "2026-11-25T18:00:00Z";
    const data: MetricsSnapshot = {
      asOf,
      runs: [],
      tasks: [
        {
          id: "1",
          title: "Patch",
          labels: ["Security"],
          createdAt: startedAt,
          startedAt,
          previousCompletion: { completedAt, reopenedAt: "2026-11-26T10:00:00Z" },
          completedAt: run.finishedAt,
          firstReview: { at: completedAt, decision: "changes_requested" },
        },
        { id: "2", title: "Review", labels: [], createdAt: startedAt, startedAt, completedAt },
      ],
      pullRequests: [
        {
          taskId: "1",
          origin: "workspace",
          openedAt: startedAt,
          mergedAt: run.finishedAt,
          firstHumanReviewAt: "2026-11-24T09:30:00Z",
          revertedAt: "2026-12-01T12:30:00Z",
        },
        {
          taskId: "2",
          origin: "imported",
          openedAt: startedAt,
          reviewedByWorkspaceAt: completedAt,
          mergedAt: completedAt,
        },
      ],
    };
    const early = reportForPeriod(data, 2, {}, "2026-11-25");
    expect(early.completed).toHaveLength(2);
    expect(deliveryMetrics(early)).toMatchObject({
      reopened: 0,
      changes: 1,
      workspace: { opened: 1, merged: 0, medianReview: 90 },
      imported: { reviewed: 1, merged: 1 },
    });
    const reopened = reportForPeriod(data, 3, {}, "2026-11-26");
    expect(reopened.open.map((t) => t.id)).toEqual(["1"]);
    const filtered = deliveryMetrics(reportForPeriod(data, 7, { labels: ["Security"] }));
    expect(filtered).toMatchObject({
      reopened: 1,
      reverted: 0,
      workspace: { merged: 1 },
      imported: { merged: 0, reviewed: 0 },
    });
  });

  it("tracks task starts and final outcomes separately from runs and excludes future closures", () => {
    const createdAt = "2026-11-26T08:00:00Z";
    const startedAt = "2026-11-29T12:00:00Z";
    const task = { createdAt, title: "Update", labels: ["Security"] };
    const data = {
      asOf,
      tasks: [
        { ...task, id: "accepted", startedAt, completedAt: asOf + "T12:00:00Z" },
        { ...task, id: "early", rejectedAt: asOf + "T08:00:00Z" },
        { ...task, id: "rejected", startedAt, rejectedAt: asOf + "T14:00:00Z" },
        { ...task, id: "failed", startedAt, failedAt: asOf + "T08:00:00Z" },
        { ...task, id: "outside", failedAt: createdAt },
        { ...task, id: "other", startedAt, labels: ["Testing"] },
      ],
      runs: [
        { ...run, id: "a", taskId: "accepted", failure: "Retry" },
        { ...run, id: "b", taskId: "accepted", failure: "Timeout" },
      ],
    };
    const report = reportForPeriod(data, 2, { labels: ["Security"] });
    expect(report.started).toHaveLength(3);
    expect(report.days[0]).toMatchObject({ started: 3, completed: 0, rejected: 0, failedTasks: 0 });
    expect(report.days[1]).toMatchObject({ started: 0, completed: 1, rejected: 2, failedTasks: 1, failed: 2 });
    expect(report.medianMinutes).toBe(1440);
    expect(report.open).toHaveLength(0);
    expect(report.taskCosts.tasks).toHaveLength(4);
    const earlier = reportForPeriod(data, 1, { labels: ["Security"] }, "2026-11-29");
    expect(earlier.open).toHaveLength(3);
    expect(earlier.rejected).toHaveLength(0);
    expect(earlier.failedTasks).toHaveLength(0);
  });

  it("counts all runs once per task under each of its labels and excludes standalone spend", () => {
    const report = reportForPeriod(snapshot, 7);
    const ranks = taskRanks(report, "Labels");
    const security = ranks.find((row) => row.name === "Security")!;
    expect(security.tasks.map((task) => task.id)).toEqual(["1", "2"]);
    expect(security.spend).toBe(120);
    expect(security.average).toBe(60);
    expect(ranks.find((row) => row.name === "Dependencies")?.spend).toBe(120);
    expect(ranks.find((row) => row.name === "Tests")?.spend).toBe(60);
    expect(report.spend).toBe(240);
  });

  it("compares each model with its own earlier spend and excludes sandbox costs", () => {
    const runs = [
      { ...run, id: "A", model: "GPT-5" },
      { ...run, id: "B", model: "Claude", modelCents: 150 },
      { ...run, id: "C", model: "GPT-5", finishedAt: "2026-11-29T10:00:00Z", modelCents: 40 },
    ];
    const data = { ...snapshot, runs };
    const previous = reportForPeriod(data, 1, {}, "2026-11-29");
    const ranks = modelRanks(reportForPeriod(data, 1), previous);
    expect(ranks.map((row) => row.name)).toEqual(["Claude", "GPT-5"]);
    expect(ranks[1]).toMatchObject({ spend: 50, share: 25, previous: 40 });
  });

  it("uses the same automation groups each day and reconciles them to the period totals", () => {
    const runs = Array.from({ length: 6 }, (_, index) => ({
      ...run,
      id: String(index),
      automation: `Check ${index}`,
      modelCents: index * 10,
      finishedAt: index < 2 ? "2026-11-29T12:00:00Z" : run.finishedAt,
    }));
    const report = reportForPeriod({ ...snapshot, runs }, 2);
    const breakdown = spendBreakdown(report, "Automation");
    const other = breakdown.segments.find((row) => row.name === "Other")!;
    expect(other.spend).toBe(30);
    expect(breakdown.days.map((day) => day[other.key])).toEqual([30, 0]);
    for (const [index, day] of breakdown.days.entries()) {
      expect(breakdown.segments.reduce((sum, row) => sum + Number(day[row.key]), 0)).toBe(report.days[index].spend);
    }
  });

  it("counts every task open during the period once and includes earlier costs through the cutoff", () => {
    const data = {
      ...snapshot,
      tasks: [
        ...snapshot.tasks,
        { ...snapshot.tasks[0], id: "ongoing", completedAt: undefined },
        { ...snapshot.tasks[0], id: "idle", completedAt: undefined },
      ],
      runs: [
        ...snapshot.runs,
        { ...run, id: "earlier", taskId: "ongoing", finishedAt: "2026-11-23T23:30:00Z" },
        { ...run, id: "new", taskId: "ongoing", finishedAt: "2026-11-26T00:00:00Z", automation: "Patch" },
        { ...run, id: "later", taskId: "ongoing" },
        { ...run, id: "scan", finishedAt: "2026-11-26T01:00:00Z" },
      ],
    };
    const report = reportForPeriod(data, 2, {}, "2026-11-26");
    expect(report.taskCosts.tasks.map((task) => task.id)).toEqual(["ongoing", "idle"]);
    expect(report.taskCosts.average).toBe(60);
    expect(report.days.map((day) => day.averageTaskCost)).toEqual([30, 60]);
    const patch = reportForPeriod(data, 2, { automations: ["Patch"] }, "2026-11-26");
    expect(patch.taskCosts.average).toBe(120);
    expect(patch.spend).toBe(60);
    expect(taskRanks(patch, "People")[0]).toMatchObject({ name: "Alex", spend: 60, average: 120 });
  });

  it("keeps later completions out of an earlier custom range", () => {
    const data = {
      ...snapshot,
      tasks: [...snapshot.tasks, { ...snapshot.tasks[0], id: "open", completedAt: undefined, waitingFor: "CI" }],
    };
    const report = reportForPeriod(data, 1, {}, "2026-11-23");
    expect(report.created.map((task) => task.id)).toEqual(["1", "open"]);
    expect(report.open[0].completedAt).toBeUndefined();
    expect(report.completed).toHaveLength(0);
    expect(report.byId.get("open")?.waitingFor).toBeUndefined();
    expect(reportForPeriod(data, 1).byId.get("open")?.waitingFor).toBe("CI");
  });

  it("combines owners with other filters and excludes standalone runs even for No Owner", () => {
    const unassigned = reportForPeriod(snapshot, 7, { owners: [UNASSIGNED_FILTER_VALUE] });
    expect(unassigned.open.map((task) => task.id)).toEqual(["3"]);
    expect(unassigned.spend).toBe(60);

    const selected = reportForPeriod(snapshot, 7, { owners: ["jamie", UNASSIGNED_FILTER_VALUE] });
    expect(selected.created.map((task) => task.id)).toEqual(["2", "3"]);
    const filtered = reportForPeriod(snapshot, 7, {
      owners: ["jamie", UNASSIGNED_FILTER_VALUE],
      labels: ["Security"],
      automations: ["Audit"],
    });
    expect(filtered.runs).toHaveLength(0);
    expect(filtered.completed).toHaveLength(0);
  });

  it("limits tasks and spend to selected automations and matching labels in the period", () => {
    const data = {
      ...snapshot,
      runs: [...snapshot.runs, { ...run, id: "patch", taskId: "1", automation: "Patch" }],
    };
    const report = reportForPeriod(data, 7, { labels: ["Security"], automations: ["Patch"] });
    expect(report.runs.map((item) => item.id)).toEqual(["patch"]);
    expect(report.completed.map((item) => item.id)).toEqual(["1"]);
    expect(report.spend).toBe(60);
    expect(reportForPeriod(data, 7, { labels: ["Tests"], automations: ["Patch"] }).runs).toHaveLength(0);
  });

  it("counts a task once for any matching label and attributes only linked runs and their spend", () => {
    const report = reportForPeriod(snapshot, 7, { labels: ["Security", "Dependencies"] });
    expect(report.completed.map((task) => task.id)).toEqual(["2", "1"]);
    expect(report.runs).toHaveLength(2);
    expect(report.failed).toHaveLength(1);
    expect(report.spend).toBe(120);
    expect(report.taskCosts.average).toBe(60);
    expect(report.medianMinutes).toBe(120);
    expect(report.timedCount).toBe(1);
    expect(report.open).toHaveLength(0);
  });

  it("counts starts and completions on their own days and retains unlinked usage for all labels", () => {
    const report = reportForPeriod(snapshot, 7);
    expect(report.days[0]).toMatchObject({ date: "2026-11-24", created: 0, completed: 1 });
    expect(report.days.at(-1)).toMatchObject({ date: asOf, created: 2, completed: 1 });
    expect(report.spend).toBe(240);
    expect(report.unlinkedSpend).toBe(60);
    expect(report.open.map((task) => task.id)).toEqual(["3"]);
  });

  it("shows a scan result and no elapsed time when the workspace has no tasks", () => {
    const report = reportForPeriod({ ...snapshot, tasks: [], runs: [snapshot.runs[2]] }, 7);
    expect(report.completed).toHaveLength(0);
    expect(report.runsOnly).toBe(true);
    expect(report.taskCosts.average).toBeNull();
    expect(report.medianMinutes).toBeNull();
    expect(report.runs[0].summary).toBe("No findings");
    expect(report.spend).toBe(60);
  });
});
