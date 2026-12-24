import type {
  FactoriesFactoryHealthFailure,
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
    failures: period.failures ?? [],
    start: days[0]?.date ?? "",
    end: days.at(-1)?.date ?? "",
    runsOnly: !period.hasTaskActivity && !tasks.size && totals.runs > 0,
  };
}

export type HealthReport = ReturnType<typeof healthPeriod>;
export type HealthAutomation = HealthReport["automations"][number];

function affectedTasks(failures: FactoriesFactoryHealthFailure[], tasks: Map<string, HealthTask>) {
  const counts = new Map<HealthTask, number>();
  for (const failure of failures) {
    const task = failure.taskKey && tasks.get(failure.taskKey);
    if (task) counts.set(task, (counts.get(task) ?? 0) + 1);
  }
  return [...counts].map(([task, count]) => ({ task, count })).sort((a, b) => b.count - a.count);
}

export const healthRowLimit = 5;

export function recurringFailures(report: HealthReport) {
  // Failure records are newest first. Automation names can be shared or renamed.
  const byId = new Map(report.automations.map((row) => [row.id, row]));
  const groups = new Map<
    string,
    { automation: HealthAutomation; reason: string; failures: FactoriesFactoryHealthFailure[] }
  >();
  for (const failure of report.failures) {
    const automation = failure.automationId && byId.get(failure.automationId);
    if (!automation) continue;
    const reason = failure.reason || "Run failed";
    const key = JSON.stringify([automation.id, reason]);
    const existing = groups.get(key);
    if (existing) existing.failures.push(failure);
    else groups.set(key, { automation, reason, failures: [failure] });
  }
  return [...groups.values()]
    .filter((group) => group.failures.length > 1)
    .sort((a, b) => b.failures.length - a.failures.length)
    .slice(0, healthRowLimit)
    .map((group) => ({ ...group, tasks: affectedTasks(group.failures, report.tasks) }));
}

export type RecurringFailure = ReturnType<typeof recurringFailures>[number];
