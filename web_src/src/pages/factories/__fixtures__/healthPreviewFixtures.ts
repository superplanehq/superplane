import type { FactoriesWorkOrder } from "@/api-client";
import { offsetDay, type MetricsRun, type MetricsSnapshot, type MetricsTask } from "../pages/metrics/metricsReport";
import { previewTaskResult } from "../pages/metrics/previewHealth";

// The metrics story opens the same task popup as the workspace board.
export function healthPreviewOrders(snapshot: MetricsSnapshot): FactoriesWorkOrder[] {
  const costs = new Map<string, number>();
  for (const run of snapshot.runs) {
    if (!run.taskId) continue;
    costs.set(run.taskId, (costs.get(run.taskId) ?? 0) + run.modelCents + run.computeCents);
  }
  return snapshot.tasks.map((task) => {
    const closedAt = task.completedAt ?? task.rejectedAt ?? task.archivedAt ?? task.failedAt;
    return {
      id: task.id,
      key: task.id,
      number: task.id.split("-").pop(),
      title: task.title,
      createdAt: task.createdAt,
      startedAt: task.startedAt,
      updatedAt: closedAt ?? task.startedAt ?? task.createdAt,
      state: closedAt ? "STATE_CLOSED" : task.startedAt ? "STATE_OPEN" : "STATE_DRAFT",
      result: previewTaskResult(task),
      assignees: task.owner ? [task.owner] : [],
      labels: task.labels.map((name) => ({ id: name, name })),
      totalCostCents: String(costs.get(task.id) ?? 0),
    };
  });
}

const review = "Review pull request";
const checks = "Fix pull request checks";
const sampleTitles = [
  "Preserve workspace filters during navigation",
  "Update the sandbox image and dependencies",
  "Add task labels to the workspace board",
  "Simplify deployment approval rules",
];

function range(start: number, count: number) {
  return Array.from({ length: count }, (_, index) => start + index);
}

// The run inspector requires a UUID in the run query parameter.
function runIdentifiers(automation: string, index: number) {
  return {
    id: `${String(index + 1).padStart(8, "0")}-0000-4000-8000-000000000000`,
    automationId: `health-${automation.toLowerCase().replace(/ /g, "-")}`,
  };
}

// Model the failure distribution separately so the Spend and Velocity stories keep their original workload.
export function healthPreviewSnapshot(base: MetricsSnapshot): MetricsSnapshot {
  const start = offsetDay(base.asOf, -29);
  const samples = base.tasks.filter((task) => task.createdAt >= start).slice(0, 205);
  if (samples.length < 205) return base;

  const runs = base.runs
    .filter((run) => run.finishedAt < start || (!run.failure && run.automation !== review))
    .map((run, index) => ({ ...run, ...runIdentifiers(run.automation, index) }));
  const time = (daysAgo: number) => new Date(Date.parse(base.asOf) + (1 - daysAgo) * 86_400_000).toISOString();
  const add = (task: number | null, automation: string, daysAgo: number, cents: number, failure?: string) => {
    runs.push({
      ...runIdentifiers(automation, runs.length),
      taskId: task === null ? undefined : samples[task].id,
      automation,
      finishedAt: time(daysAgo),
      modelCents: cents,
      computeCents: 0,
      failure,
    });
  };

  addReviewRuns(add);
  addFailures(add);
  addRevisions(add);

  const replacements = sampleTasks(samples, runs);
  return { asOf: base.asOf, runs, tasks: base.tasks.map((task) => replacements.get(task.id) ?? task) };
}

type AddRun = (task: number | null, automation: string, daysAgo: number, cents: number, failure?: string) => void;

function addReviewRuns(add: AddRun) {
  // The first 66 tasks have multiple failures in the same automation. Some have failures in several.
  const reviewTasks = [...range(0, 36), ...range(66, 61)];
  const reviewError = "Review process exited with code 1";
  // Between two groups of passes, 95 consecutive reviews fail on 63 tasks. The last eight fail again.
  for (let i = 0; i < 390; i++) {
    const daysAgo = i < 120 ? 7.9 - i / 120 : 3.1 - ((i - 120) / 270) * 2.9;
    const task = i < 80 ? i % 4 : 4 + (i % 93);
    add(reviewTasks[task], review, daysAgo, task < 4 ? 190 - task * 30 : 67 + (i % 49));
  }
  for (let i = 0; i < 95; i++) {
    add(reviewTasks[i % 63], review, 6.8 - (i * 3.6) / 95, i < 75 ? 1 : 0, reviewError);
  }
  for (let i = 0; i < 65; i++) {
    const task = i < 34 ? 63 + i : (i - 2) % 36;
    add(reviewTasks[task], review, 2.9 - (i * 2.6) / 65, 80, reviewError);
  }
  for (let i = 0; i < 8; i++) add(i % 6, review, 0.1 - i / 120, i < 4 ? 3 : 2, reviewError);
}

function addFailures(add: AddRun) {
  const checkTasks = [...range(34, 32), ...range(127, 59)];
  let sequence = 0;
  const failures = (automation: string, reason: string, tasks: number[], count: number, cents: number) => {
    for (let i = 0; i < count; i++) {
      const daysAgo = 0.2 + ((sequence++ * 73) % 2900) / 100;
      add(tasks[i % tasks.length], automation, daysAgo, Math.floor(cents / count) + Number(i < cents % count), reason);
    }
  };
  // The same missing check affects 30 tasks in docs and 57 in the main repository.
  const missingCheck = "Expected CI check missing";
  failures(checks, missingCheck, checkTasks.slice(0, 30), 38, 0);
  failures(checks, missingCheck, checkTasks.slice(30, 87), 57, 0);
  failures(checks, "CI check still pending", checkTasks.slice(0, 8), 8, 0);
  failures(checks, "Automatic fixes reached the attempt limit", checkTasks.slice(8, 17), 20, 0);
  failures(checks, "Check repair failed", [...checkTasks.slice(17, 32), ...checkTasks.slice(87)], 29, 94);
  failures("Merge confidence", "Assessment failed", [...range(5, 5), ...range(5, 4), ...range(186, 11)], 25, 865);
  failures("Address PR feedback", "Feedback update failed", [10, 11, 12, 10, 11, ...range(156, 13)], 21, 272);
  failures("Implement", "Implementation failed", [...range(13, 2), ...range(169, 16)], 20, 581);
  failures("Review request", "Reviewer selection failed", [15, 185, ...range(197, 8)], 11, 161);
  failures("Backlog", "Task analysis failed", range(12, 8), 8, 14);
  failures("Deploy to Preview", "Deployment failed", [21, 22], 2, 38);
  failures("PR Closure", "Task update failed", [24], 1, 0);
  for (const day of [17, 11, 0.4]) add(null, "Fix main CI failures", day, 0, "Build failed");
}

function addRevisions(add: AddRun) {
  // Revisions can trigger several successful runs on one task, even when it never completes.
  for (const task of range(0, 4)) {
    for (let round = 0; round < 30 - task * 4; round++) {
      const daysAgo = 7.95 - round * 0.25;
      add(task, "Merge confidence", daysAgo, 68);
      add(task, checks, daysAgo - 0.01, 8);
      add(task, "Review request", daysAgo - 0.02, 17);
    }
  }

  // Separate frequent low-cost checks, revision-heavy work, and a few costly runs.
  for (const round of range(0, 24)) add(4, checks, 6 - round / 5, 3);
  for (const round of range(0, 12)) {
    add(92, "Merge confidence", 6 - round / 3, 68);
    add(92, checks, 5.99 - round / 3, 8);
  }
  add(120, "Implement", 4, 940);
  add(120, "Address PR feedback", 2, 156);
}

function sampleTasks(samples: MetricsTask[], runs: MetricsRun[]) {
  const byTask = new Map<string, string[]>();
  for (const run of runs) {
    if (!run.taskId) continue;
    const group = byTask.get(run.taskId) ?? [];
    group.push(run.finishedAt);
    byTask.set(run.taskId, group);
  }
  const replacements = new Map<string, MetricsTask>();
  samples.forEach(({ id, title, owner, labels, source }, index) => {
    const times = byTask.get(id)!.sort();
    const startedAt = times[0];
    const last = times[times.length - 1];
    const task: MetricsTask = {
      id,
      title: sampleTitles[index] ?? title,
      owner,
      labels,
      source,
      createdAt: startedAt,
      startedAt,
    };
    if (index % 10 === 1) task.archivedAt = last;
    else if (index % 4 !== 0) task.completedAt = last;
    replacements.set(id, task);
  });
  return replacements;
}
