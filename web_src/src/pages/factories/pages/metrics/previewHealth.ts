import type {
  FactoriesFactoryHealthPeriod,
  FactoriesFactoryHealthStreak,
  FactoriesFactoryHealthTotals,
  FactoriesWorkOrderResult,
} from "@/api-client";
import { spendOf, type MetricsReport, type MetricsRun, type MetricsTask } from "./metricsReport";

// Storybook only. All counts and examples use the same filtered runs, newest first.
function groupRuns(runs: MetricsRun[], key: (run: MetricsRun) => string | undefined) {
  const groups = new Map<string, MetricsRun[]>();
  for (const run of runs) {
    const id = key(run);
    if (!id) continue;
    const group = groups.get(id);
    if (group) group.push(run);
    else groups.set(id, [run]);
  }
  return groups;
}

function repeatedFailures(failed: MetricsRun[]) {
  // Attribute a task to the day its first repeat occurred, even across midnight.
  const repeats: MetricsRun[] = [];
  for (const runs of groupRuns(failed, (run) => run.taskId).values()) {
    const seen = new Set<string>();
    for (const run of runs.reverse()) {
      if (seen.has(run.automation)) {
        repeats.push(run);
        break;
      }
      seen.add(run.automation);
    }
  }
  return repeats;
}

type Streak = { first: MetricsRun; last: MetricsRun; count: number; recovery?: MetricsRun };

// In newest-first order, a pass immediately before a streak is the run that ended it.
function failureStreaks(runs: MetricsRun[]) {
  let ongoing: Streak | undefined;
  let longestRecovered: Streak | undefined;
  let start = 0;
  for (let i = 0; i <= runs.length; i++) {
    if (runs[i]?.failure) continue;
    const count = i - start;
    if (count >= 3) {
      const streak = { first: runs[i - 1], last: runs[start], count, recovery: runs[start - 1] };
      if (start === 0) ongoing = streak;
      else if (!longestRecovered || count > longestRecovered.count) longestRecovered = streak;
    }
    start = i + 1;
  }
  return [ongoing, longestRecovered].filter((streak) => streak !== undefined);
}

function serializeStreak(streak?: Streak): FactoriesFactoryHealthStreak | undefined {
  if (!streak) return undefined;
  return {
    count: streak.count,
    firstFailureAt: streak.first.finishedAt,
    lastFailureAt: streak.last.finishedAt,
    recoveredAt: streak.recovery?.finishedAt,
  };
}

export function previewTaskResult(task: MetricsTask): FactoriesWorkOrderResult {
  if (task.completedAt) return "RESULT_COMPLETED";
  if (task.rejectedAt) return "RESULT_REJECTED";
  if (task.archivedAt) return "RESULT_ARCHIVED";
  if (task.failedAt) return "RESULT_FAILED";
  return "RESULT_UNSPECIFIED";
}

function micros(cents: number) {
  return String(Math.round(cents * 10_000));
}

function previewTotals(runs: MetricsRun[], failed: MetricsRun[], repeats: number): FactoriesFactoryHealthTotals {
  return {
    finishedRuns: runs.length,
    failedRuns: failed.length,
    failedCostMicros: micros(spendOf(failed)),
    affectedTasks: groupRuns(failed, (run) => run.taskId).size,
    repeatedFailureTasks: repeats,
  };
}

export function previewHealthTotals(report: MetricsReport) {
  return previewTotals(report.runs, report.failed, repeatedFailures(report.failed).length);
}

// Feed the same view as the live endpoint without inventing separate presentation behavior.
export function previewHealth(report: MetricsReport): FactoriesFactoryHealthPeriod {
  const repeats = repeatedFailures(report.failed);
  const repeatsByDay = groupRuns(repeats, (run) => run.finishedAt.slice(0, 10));
  const runsByDay = groupRuns(report.runs, (run) => run.finishedAt.slice(0, 10));
  return {
    totals: previewTotals(report.runs, report.failed, repeats.length),
    days: report.days.map(({ date }) => {
      const runs = runsByDay.get(date) ?? [];
      return {
        date,
        totals: previewTotals(
          runs,
          runs.filter((run) => run.failure),
          repeatsByDay.get(date)?.length ?? 0,
        ),
      };
    }),
    hasTaskActivity: report.hasTaskActivity,
    automations: report.automations.map(({ name, runs, failed }) => {
      const days = groupRuns(runs, (run) => run.finishedAt.slice(0, 10));
      const latestSuccess = runs.find((run) => !run.failure);
      const streaks = failureStreaks(runs);
      return {
        id: runs[0].automationId ?? name,
        name,
        finishedRuns: runs.length,
        failedRuns: failed.length,
        failedCostMicros: micros(spendOf(failed)),
        latestFailure: failed[0]?.failure,
        latestSuccessRunId: latestSuccess?.automationId ? latestSuccess.id : undefined,
        latestSuccessAt: latestSuccess?.finishedAt,
        ongoingStreak: serializeStreak(streaks.find((s) => !s.recovery)),
        longestRecoveredStreak: serializeStreak(streaks.find((s) => s.recovery)),
        dailyFinished: report.days.map(({ date }) => days.get(date)?.length ?? 0),
        dailyFailed: report.days.map(({ date }) => days.get(date)?.filter((run) => run.failure).length ?? 0),
      };
    }),
    failures: report.failed.map((run) => ({
      id: run.id,
      automationId: run.automationId ?? run.automation,
      automationName: run.automation,
      taskKey: run.taskId,
      reason: run.failure,
      finishedAt: run.finishedAt,
      costMicros: micros(spendOf([run])),
    })),
    taskActivity: [...groupRuns(report.runs, (run) => run.taskId)].flatMap(([key, runs]) => {
      const task = report.byId.get(key);
      if (!task) return [];
      const result = previewTaskResult(task);
      return [
        {
          key,
          title: task.title,
          result,
          state: result !== "RESULT_UNSPECIFIED" ? "STATE_CLOSED" : task.startedAt ? "STATE_OPEN" : "STATE_DRAFT",
          finishedRuns: runs.length,
          failedRuns: runs.filter((r) => r.failure).length,
          costMicros: micros(spendOf(runs)),
        },
      ];
    }),
  };
}
