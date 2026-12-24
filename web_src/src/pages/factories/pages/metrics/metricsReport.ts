import { UNASSIGNED_FILTER_VALUE } from "../../lib/workOrderListModel";

// Presentation data for one workspace. Timestamps and calendar days are UTC.
// Each run in this preview is finished and includes only its own recorded usage.
export interface MetricsSnapshot {
  asOf: string;
  tasks: MetricsTask[];
  runs: MetricsRun[];
  pullRequests?: MetricsPullRequest[];
  outcomes?: WorkspaceOutcome[];
}

// Each record represents a result confirmed by the source system. Task labels
// are filters, not evidence that the underlying problem was resolved.
export interface WorkspaceOutcome {
  name: string;
  description: string;
  sources?: string[];
  icon?: "bug" | "shield" | "code";
  records: { taskId: string; at: string; evidence: string }[];
}

export interface MetricsTask {
  id: string;
  title: string;
  owner?: { id: string; name: string; avatarUrl?: string };
  source?: string;
  labels: string[];
  createdAt: string;
  startedAt?: string;
  // Total execution time from creation through closure, including earlier attempts.
  runningMinutes?: number;
  completedAt?: string;
  rejectedAt?: string;
  failedAt?: string;
  archivedAt?: string;
  previousCompletion?: { completedAt: string; reopenedAt: string };
  firstReview?: { at: string; decision: "accepted" | "changes_requested" };
  waitingFor?: string;
  evidence?: string;
}

export interface MetricsPullRequest {
  taskId: string;
  origin: "workspace" | "imported";
  openedAt: string;
  firstHumanReviewAt?: string;
  reviewedByWorkspaceAt?: string;
  mergedAt?: string;
  closedUnmergedAt?: string;
  revertedAt?: string;
}

export interface MetricsRun {
  id: string;
  automationId?: string;
  automation: string;
  finishedAt: string;
  taskId?: string;
  model?: string;
  modelCents: number;
  computeCents: number;
  failure?: string;
  summary?: string;
}

const dayMs = 86_400_000;
export function offsetDay(day: string, shift: number) {
  return new Date(Date.parse(day) + shift * dayMs).toISOString().slice(0, 10);
}

export const formatCount = new Intl.NumberFormat("en-US").format;
export const formatRate = new Intl.NumberFormat("en-US", { style: "percent", maximumFractionDigits: 1 }).format;
const dollars = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD" });

export function formatSpend(cents: number) {
  return dollars.format(cents / 100);
}

export function dateLabel(day: string, year = false) {
  return new Date(day).toLocaleDateString("en-US", {
    timeZone: "UTC",
    month: "short",
    day: "numeric",
    year: year ? "numeric" : undefined,
  });
}

export function elapsedMinutes(task: MetricsTask, end = task.completedAt) {
  return minutesBetween(task.startedAt, end);
}

function minutesBetween(start?: string, end?: string) {
  if (!start || !end) return null;
  const minutes = (Date.parse(end) - Date.parse(start)) / 60_000;
  return minutes >= 0 ? Math.round(minutes) : null;
}

export function median(values: number[]) {
  if (!values.length) return null;
  const sorted = [...values].sort((a, b) => a - b);
  const middle = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[middle] : Math.round((sorted[middle - 1] + sorted[middle]) / 2);
}

export function spendOf(runs: MetricsRun[]) {
  return runs.reduce((sum, run) => sum + run.modelCents + run.computeCents, 0);
}

function runHealth(runs: MetricsRun[], failed: MetricsRun[]) {
  return {
    successRate: runs.length ? (runs.length - failed.length) / runs.length : null,
    failedSpend: spendOf(failed),
    affectedTasks: new Set(failed.flatMap((run) => (run.taskId ? [run.taskId] : []))).size,
  };
}

function deliveryTiming(completed: MetricsTask[]) {
  const times = completed.map((task) => elapsedMinutes(task)).filter((time) => time !== null);
  return { medianMinutes: median(times), timedCount: times.length };
}

// Health includes work in Draft, even when a task never opened.
function healthTiming(closed: MetricsTask[]) {
  const running: number[] = [];
  const waiting: number[] = [];
  for (const task of closed) {
    const elapsed = minutesBetween(task.createdAt, closedAt(task));
    if (elapsed === null || task.runningMinutes === undefined || task.runningMinutes < 0) continue;
    const active = Math.min(task.runningMinutes, elapsed);
    running.push(active);
    waiting.push(elapsed - active);
  }
  return { running: median(running), waiting: median(waiting), healthSampleSize: running.length };
}

function closedAt(task: MetricsTask) {
  return task.completedAt ?? task.rejectedAt ?? task.failedAt ?? task.archivedAt;
}

// Only the last closure that still applies at the cutoff counts as an outcome.
function taskAtCutoff(task: MetricsTask, afterEnd: string, current: boolean): MetricsTask {
  const visible = { ...task };
  // Wait reasons are current status notes with no historical timestamp.
  if (!current) visible.waitingFor = undefined;
  if (task.startedAt && task.startedAt >= afterEnd) {
    visible.startedAt = undefined;
    visible.waitingFor = undefined;
  }
  if (task.firstReview && task.firstReview.at >= afterEnd) visible.firstReview = undefined;
  const closed = closedAt(task);
  if (closed && closed >= afterEnd) {
    visible.completedAt = undefined;
    visible.runningMinutes = undefined;
    visible.rejectedAt = undefined;
    visible.failedAt = undefined;
    visible.archivedAt = undefined;
    visible.evidence = undefined;
  }
  const prior = task.previousCompletion;
  if (prior && prior.reopenedAt >= afterEnd) {
    visible.previousCompletion = undefined;
    if (prior.completedAt < afterEnd) visible.completedAt = prior.completedAt;
  }
  return visible;
}

// The date range selects tasks. The amount includes all their runs up to the cutoff.
function costsForTasks(tasks: MetricsTask[], runs: MetricsRun[], start: string, afterEnd: string) {
  const included = tasks.filter((task) => task.createdAt < afterEnd && (closedAt(task) ?? start) >= start);
  const byId = new Map<string, number>(included.map((task) => [task.id, 0]));
  let total = 0;
  for (const run of runs) {
    if (!run.taskId || run.finishedAt >= afterEnd) continue;
    const previous = byId.get(run.taskId);
    if (previous === undefined) continue;
    const cost = run.modelCents + run.computeCents;
    byId.set(run.taskId, previous + cost);
    total += cost;
  }
  return { tasks: included, byId, total, average: included.length ? total / included.length : null };
}

export const sampleDays = 60;

interface MetricsFilters {
  labels?: string[];
  automations?: string[];
  owners?: string[];
}

export function reportForPeriod(
  snapshot: MetricsSnapshot,
  length: number,
  { labels = [], automations: selectedAutomations = [], owners = [] }: MetricsFilters = {},
  end = snapshot.asOf,
) {
  const start = offsetDay(end, 1 - length);
  const afterEnd = offsetDay(end, 1);
  const inPeriod = (time?: string) => Boolean(time && time >= start && time < afterEnd);
  const scopedRuns = snapshot.runs.filter(
    (run) => inPeriod(run.finishedAt) && (!selectedAutomations.length || selectedAutomations.includes(run.automation)),
  );
  const linkedIds = new Set(scopedRuns.map((run) => run.taskId));
  const tasks = snapshot.tasks.filter((task) => {
    if (task.createdAt >= afterEnd) return false;
    if (owners.length && !owners.includes(task.owner?.id ?? UNASSIGNED_FILTER_VALUE)) return false;
    if (selectedAutomations.length && !linkedIds.has(task.id)) return false;
    return !labels.length || task.labels.some((label) => labels.includes(label));
  });
  const visibleTasks = tasks.map((task) => taskAtCutoff(task, afterEnd, end === snapshot.asOf));
  const byId = new Map(visibleTasks.map((task) => [task.id, task]));
  const scopedSources = new Set(visibleTasks.map((task) => task.source));
  const outcomes = snapshot.outcomes
    ?.filter((outcome) => !outcome.sources || outcome.sources.some((source) => scopedSources.has(source)))
    .map((outcome) => ({
      ...outcome,
      records: outcome.records
        .filter((record) => byId.has(record.taskId) && inPeriod(record.at))
        .sort((a, b) => b.at.localeCompare(a.at)),
    }));
  const created = visibleTasks.filter((task) => inPeriod(task.createdAt));
  const started = visibleTasks.filter((task) => inPeriod(task.startedAt));
  const closed = visibleTasks.filter((task) => inPeriod(closedAt(task)));
  const rejected = visibleTasks.filter((task) => inPeriod(task.rejectedAt));
  const failedTasks = visibleTasks.filter((task) => inPeriod(task.failedAt));
  const completed = visibleTasks
    .filter((task) => inPeriod(task.completedAt))
    .sort((a, b) => b.completedAt!.localeCompare(a.completedAt!));
  const open = visibleTasks
    .filter((task) => task.startedAt && !closedAt(task))
    .sort((a, b) => a.startedAt!.localeCompare(b.startedAt!));
  const requiresTask = labels.length > 0 || owners.length > 0;
  const runs = scopedRuns
    .filter((run) => !requiresTask || (run.taskId && byId.has(run.taskId)))
    .sort((a, b) => b.finishedAt.localeCompare(a.finishedAt));
  const failed = runs.filter((run) => run.failure);
  const taskCosts = costsForTasks(visibleTasks, snapshot.runs, start, afterEnd);
  const days = Array.from({ length }, (_, i) => {
    const date = offsetDay(start, i);
    const finished = completed.filter((task) => task.completedAt?.startsWith(date));
    const dailyRuns = runs.filter((run) => run.finishedAt.startsWith(date));
    const dailyFailed = dailyRuns.filter((run) => run.failure);
    return {
      date,
      ...healthTiming(closed.filter((task) => closedAt(task)?.startsWith(date))),
      ...runHealth(dailyRuns, dailyFailed),
      created: created.filter((task) => task.createdAt.startsWith(date)).length,
      started: started.filter((task) => task.startedAt?.startsWith(date)).length,
      rejected: rejected.filter((task) => task.rejectedAt?.startsWith(date)).length,
      archived: closed.filter((task) => task.archivedAt?.startsWith(date)).length,
      failedTasks: failedTasks.filter((task) => task.failedAt?.startsWith(date)).length,
      completed: finished.length,
      spend: spendOf(dailyRuns),
      averageTaskCost: costsForTasks(visibleTasks, snapshot.runs, date, offsetDay(date, 1)).average,
      model: dailyRuns.reduce((sum, run) => sum + run.modelCents, 0),
      compute: dailyRuns.reduce((sum, run) => sum + run.computeCents, 0),
      elapsed: deliveryTiming(finished).medianMinutes,
      runs: dailyRuns.length,
      failed: dailyFailed.length,
    };
  });
  const automations = Array.from(new Set(runs.map((run) => run.automation)), (name) => {
    const group = runs.filter((run) => run.automation === name);
    return { name, runs: group, spend: spendOf(group), failed: group.filter((run) => run.failure) };
  }).sort((a, b) => b.spend - a.spend);
  const hasTaskActivity =
    [created, started, open, closed].some((list) => list.length > 0) ||
    Boolean(outcomes?.some((outcome) => outcome.records.length > 0));
  return {
    start,
    end,
    ...healthTiming(closed),
    ...deliveryTiming(completed),
    ...runHealth(runs, failed),
    days,
    hasTaskActivity,
    runsOnly: runs.length > 0 && !hasTaskActivity,
    started,
    rejected,
    failedTasks,
    archived: closed.filter((task) => task.archivedAt),
    outcomes,
    pullRequests: snapshot.pullRequests?.filter((pr) => byId.has(pr.taskId) && pr.openedAt < afterEnd),
    created,
    byId,
    open,
    completed,
    taskCosts,
    runs,
    failed,
    automations,
    spend: spendOf(runs),
    modelSpend: runs.reduce((sum, run) => sum + run.modelCents, 0),
    unlinkedSpend: spendOf(runs.filter((run) => !run.taskId)),
  };
}

export type MetricsReport = ReturnType<typeof reportForPeriod>;
