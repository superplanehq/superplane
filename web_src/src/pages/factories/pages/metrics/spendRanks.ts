import type { MetricsReport, MetricsRun, MetricsTask } from "./metricsReport";

export type TaskGroup = "People" | "Sources" | "Labels";

type Group = { id: string; name: string; avatarUrl?: string };

export function groupsFor(task: MetricsTask, group: TaskGroup): Group[] {
  if (group === "People") return [task.owner ?? { id: "unassigned", name: "No Owner" }];
  if (group === "Sources") {
    const name = task.source ?? "Unknown source";
    return [{ id: name, name }];
  }
  if (!task.labels.length) return [{ id: "unlabeled", name: "Unlabeled" }];
  return Array.from(new Set(task.labels), (name) => ({ id: `label-${name}`, name }));
}

function bySpend(a: { spend: number; name: string }, b: { spend: number; name: string }) {
  return b.spend - a.spend || a.name.localeCompare(b.name);
}

export function taskRanks(report: MetricsReport, group: TaskGroup) {
  const periodCosts = new Map<string, number>();
  for (const run of report.runs) {
    if (!run.taskId) continue;
    const cost = run.modelCents + run.computeCents;
    periodCosts.set(run.taskId, (periodCosts.get(run.taskId) ?? 0) + cost);
  }
  const cost = (task: MetricsTask) => periodCosts.get(task.id) ?? 0;
  const groups = new Map<string, Group & { tasks: MetricsTask[] }>();
  for (const task of report.taskCosts.tasks) {
    for (const item of groupsFor(task, group)) {
      const row = groups.get(item.id) ?? { ...item, tasks: [] as MetricsTask[] };
      row.tasks.push(task);
      groups.set(item.id, row);
    }
  }
  // Spend uses the selected period. Average uses full task costs, as in the headline.
  return Array.from(groups.values(), (row) => {
    const fullCost = row.tasks.reduce((sum, task) => sum + (report.taskCosts.byId.get(task.id) ?? 0), 0);
    return {
      ...row,
      taskCount: row.tasks.length,
      spend: row.tasks.reduce((sum, task) => sum + cost(task), 0),
      average: fullCost / row.tasks.length,
    };
  }).sort(bySpend);
}

function modelTotals(runs: MetricsRun[]) {
  const models = new Map<string, number>();
  for (const run of runs) {
    if (!run.modelCents) continue;
    const name = run.model ?? "Unknown model";
    models.set(name, (models.get(name) ?? 0) + run.modelCents);
  }
  return models;
}

type SpendRow = Group & { spend: number };

export function modelShares(models: SpendRow[], modelSpend: number, earlier: Map<string, number>) {
  return models
    .map((row) => ({
      ...row,
      share: modelSpend ? (row.spend * 100) / modelSpend : 0,
      previous: earlier.get(row.id) ?? null,
    }))
    .sort(bySpend);
}

export function modelRanks(report: MetricsReport, previous?: MetricsReport) {
  const models = Array.from(modelTotals(report.runs), ([name, spend]) => ({ id: name, name, spend }));
  return modelShares(models, report.modelSpend, modelTotals(previous?.runs ?? []));
}

export type SpendRankings = {
  Models: ReturnType<typeof modelShares>;
} & Record<TaskGroup, (SpendRow & { taskCount: number; average: number | null })[]>;
