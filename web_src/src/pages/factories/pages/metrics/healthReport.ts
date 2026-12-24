import type {
  FactoriesFactoryHealthPeriod,
  FactoriesFactoryHealthTaskActivity,
  FactoriesFactoryHealthTotals,
} from "@/api-client";

export function healthTotals(totals: FactoriesFactoryHealthTotals = {}) {
  const runs = totals.finishedRuns ?? 0;
  const failed = totals.failedRuns ?? 0;
  return {
    runs,
    failed,
    successRate: runs ? (runs - failed) / runs : null,
    failedSpend: Number(totals.failedCostMicros ?? 0) / 10_000,
    affectedTasks: totals.affectedTasks ?? 0,
    repeatedFailureTasks: totals.repeatedFailureTasks ?? 0,
  };
}

function taskOutcome(task: FactoriesFactoryHealthTaskActivity) {
  if (task.state === "STATE_OPEN") return "Open";
  if (task.state === "STATE_DRAFT") return "Draft";
  switch (task.result) {
    case "RESULT_COMPLETED":
      return "Completed";
    case "RESULT_ARCHIVED":
      return "Archived";
    case "RESULT_REJECTED":
      return "Rejected";
    case "RESULT_FAILED":
      return "Failed";
    case "RESULT_PR_CLOSED":
      return "PR closed";
    default:
      return task.state === "STATE_CLOSED" ? "Closed" : undefined;
  }
}

function taskActivity(task: FactoriesFactoryHealthTaskActivity, key: string) {
  return {
    key,
    title: task.title || key,
    archived: task.archived ?? false,
    outcome: taskOutcome(task),
    runs: task.finishedRuns ?? 0,
    failed: task.failedRuns ?? 0,
    // Compare integer micros. Round only when displaying money.
    spend: Number(task.costMicros ?? 0),
  };
}

export type HealthTask = ReturnType<typeof taskActivity>;

export function healthPeriod(period: FactoriesFactoryHealthPeriod) {
  const totals = healthTotals(period.totals);
  const days = (period.days ?? []).map((day) => ({ date: day.date ?? "", ...healthTotals(day.totals) }));
  const automations = (period.automations ?? []).map((row) => ({
    id: row.id ?? "",
    name: row.name || "Unknown automation",
    runs: row.finishedRuns ?? 0,
    failed: row.failedRuns ?? 0,
    spend: Number(row.failedCostMicros ?? 0) / 10_000,
    latestFailure: row.latestFailure,
    latestSuccessRunId: row.latestSuccessRunId,
    latestSuccessAt: row.latestSuccessAt,
    ongoingStreak: row.ongoingStreak,
    longestRecoveredStreak: row.longestRecoveredStreak,
    daily: days.map(({ date }, index) => ({
      date,
      count: row.dailyFinished?.[index] ?? 0,
      failed: row.dailyFailed?.[index] ?? 0,
    })),
  }));
  const tasks = new Map<string, HealthTask>();
  for (const task of period.tasks ?? []) {
    if (task.key && task.finishedRuns) tasks.set(task.key, taskActivity(task, task.key));
  }
  return {
    ...totals,
    days,
    automations,
    tasks,
    recurringFailures: period.recurringFailures ?? [],
    start: days[0]?.date ?? "",
    end: days.at(-1)?.date ?? "",
    runsOnly: !period.hasTaskActivity && !tasks.size && totals.runs > 0,
  };
}

export type HealthReport = ReturnType<typeof healthPeriod>;
export type HealthAutomation = HealthReport["automations"][number];

export function recurringFailures(report: HealthReport) {
  return report.recurringFailures.flatMap((group) => {
    const automation = report.automations.find((row) => row.id === group.automationId);
    if (!automation) return [];
    const tasks = (group.tasks ?? []).flatMap(({ taskKey, count }) => {
      const task = taskKey && report.tasks.get(taskKey);
      return task ? [{ task, count: count ?? 0 }] : [];
    });
    return [{ ...group, automation, tasks, reason: group.reason || "Run failed", count: group.count ?? 0 }];
  });
}

export type RecurringFailure = ReturnType<typeof recurringFailures>[number];
