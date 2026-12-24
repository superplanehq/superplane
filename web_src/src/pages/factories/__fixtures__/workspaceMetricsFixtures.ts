import type {
  MetricsPullRequest,
  MetricsRun,
  MetricsSnapshot,
  MetricsTask,
  WorkspaceOutcome,
} from "../pages/metrics/metricsReport";
import { ORGANIZATION_USERS } from "./factoryPageIds";

const asOf = "2026-12-24";
const midnight = Date.parse(`${asOf}T00:00:00Z`);

function timestamp(daysAgo: number, minute: number) {
  return new Date(midnight + (minute - daysAgo * 1440) * 60_000).toISOString();
}

// Synthetic workload, newest day first. The previous month drives the comparison.
const dailyIntake = [
  18, 33, 48, 27, 9, 11, 28, 19, 24, 18, 12, 5, 4, 16, 15, 21, 18, 13, 4, 3, 14, 16, 26, 27, 12, 8, 4, 13, 15, 18, 10,
  9, 4, 3, 10, 10, 12, 11, 7, 3, 3, 8, 11, 10, 9, 6, 3, 2, 8, 7, 9, 6, 5, 3, 2, 6, 6, 4, 8, 6,
];

const samplePeople = [
  ...ORGANIZATION_USERS,
  { id: "sample-5", name: "Morgan Chen" },
  { id: "sample-6", name: "Priya Rao" },
  { id: "sample-7", name: "Sam Rivera" },
  { id: "sample-8", name: "Jordan Taylor" },
];

// Keep assignment uneven and stable when the date range changes.
function sampleOwner(index: number) {
  const slot = (index * 37) % 100;
  const owner = [32, 58, 72, 83, 88, 91, 93, 94].findIndex((limit) => slot < limit);
  return samplePeople[owner];
}

// Assign a sample model to each automation without changing its recorded costs.
const models: Record<string, string> = {
  Implement: "Claude Opus 4.6",
  "Review pull request": "Claude Opus 4.6",
  "Merge confidence": "Claude Sonnet 4.6",
  "Address PR feedback": "Claude Sonnet 4.6",
  "Review request": "GPT-5 mini",
  "CloudFlare security audit": "GPT-5",
  "Security scan": "GPT-5",
  Backlog: "GPT-5",
  "Fix pull request checks": "Claude Haiku 4.5",
  "Check for exposed keys": "Claude Haiku 4.5",
};

function withModel(run: MetricsRun): MetricsRun {
  if (!run.modelCents) return run;
  return { ...run, model: models[run.automation] ?? "GPT-4o" };
}

const areas = [
  "automation",
  "workspace",
  "integration",
  "approval",
  "workflow",
  "deployment",
  "runner",
  "sandbox",
  "notification",
  "pipeline",
  "task",
  "repository",
  "webhook",
  "release",
  "agent",
  "billing",
  "project",
  "session",
  "invitation",
  "artifact",
  "dashboard",
  "organization",
  "account",
  "permission",
];
const features = [
  "list",
  "settings",
  "details",
  "history",
  "search",
  "filters",
  "sidebar",
  "editor",
  "menu",
  "dialog",
  "form",
  "preview",
];

const sources = {
  "ESLint AutoFix": ["ESLint", "Extract the $ validation rules"],
  "CloudFlare security audit": ["Security", "Restrict access to the $ endpoint"],
  "E2E Pruner": ["E2E", "Remove duplicate coverage for the $"],
  "GitHub issues": ["Bug fix", "Preserve the $ state after refresh"],
  "Sentry exceptions": ["Bug fix", "Handle an empty response in the $"],
  "Dependabot alerts": ["Dependencies", "Update dependencies for the $"],
  "Fix main CI failures": ["CI", "Fix the flaky $ test"],
  "Import new pull requests into Verify": ["Maintenance", "Simplify the $ loading state"],
} as const;
type Source = keyof typeof sources;

function intakeFor(slot: number, lintTasks: number, day: number, index: number): Source {
  if (slot < lintTasks) return "ESLint AutoFix";
  if (slot === lintTasks && day % 3 !== 0) return "CloudFlare security audit";
  if (slot === lintTasks + 1 && day % 4 === 1) return "E2E Pruner";
  if (index % 4 === 0) return "Import new pull requests into Verify";
  if (index % 11 === 0) return "Fix main CI failures";
  if (index % 7 === 0) return "Sentry exceptions";
  if (index % 13 === 0) return "Dependabot alerts";
  return "GitHub issues";
}

// A scheduled run can create several tasks. Its cost appears once in workspace spend.
function discoveryRuns(day: number, lintTasks: number): MetricsRun[] {
  const scheduled = (automation: string, minutes: number, modelCents: number, summary: string): MetricsRun => ({
    id: `schedule-${day}-${minutes}`,
    automation,
    finishedAt: timestamp(day, 540 + minutes),
    modelCents,
    computeCents: Math.ceil(minutes / 5),
    summary,
  });
  return [
    scheduled(
      "ESLint AutoFix",
      4,
      27 + ((day * 13) % 32),
      `Created ${lintTasks === 1 ? "1 task" : `${lintTasks} tasks`} to simplify code flagged by ESLint.`,
    ),
    scheduled(
      "E2E Pruner",
      6,
      30 + ((day * 11) % 46),
      day % 4 === 1 ? "Created a task to remove redundant tests." : "Task outcome unavailable.",
    ),
    scheduled(
      "CloudFlare security audit",
      13,
      90 + ((day * 47) % 150),
      day % 3 === 0 ? "No new findings. No tasks created." : "Created a task to restrict access to an endpoint.",
    ),
  ];
}

type RecordRun = (automation: string, minute: number, model: number, compute: number, failure?: string) => void;

function verify(record: RecordRun, index: number, day: number, start: number, end: number) {
  // A new commit can trigger several checks and another round of review.
  const rounds = 1 + ((index * 7 + day) % 5);
  for (let round = 0; round < rounds; round++) {
    const at = start + Math.floor(((end - start) * round) / rounds);
    const attempt = index * 7 + round;
    const timedOut = attempt % 67 === 0;
    record("Merge confidence", at + 3, 57, 2, timedOut ? "The comparison timed out." : undefined);
    if (!timedOut) record("Review request", at + 5, 16, 1);
    record(
      "Fix pull request checks",
      at + 21,
      6,
      2,
      attempt % 10 === 0 ? "The checks failed after the fix." : undefined,
    );
    // Simulate higher review volume in the last week.
    const recent = day - Math.floor(at / 1440) < 7;
    if (recent || attempt % 13 === 0) {
      record(
        "Review pull request",
        at + 9,
        recent ? 62 : 102,
        2,
        attempt % 3 === 0 ? "The review did not finish." : undefined,
      );
    }
    if (round + 1 < rounds && attempt % 3 !== 0) {
      record(
        "Address PR feedback",
        at + 34,
        39,
        2,
        attempt % 31 === 0 ? "The branch changed during the update." : undefined,
      );
    }
  }
  if (index % 12 === 0) record("Resolve PR conflicts", end - 15, 19, 1);
  if (index % 79 === 0) record("Deploy to Preview", end - 6, 0, 20);
}

function creationMinute(source: Source, slot: number, count: number) {
  if (source === "ESLint AutoFix") return 543;
  if (source === "E2E Pruner") return 545;
  if (source === "CloudFlare security audit") return 552;
  return 545 + Math.floor((650 * slot) / count);
}

function buildWorkspace(): MetricsSnapshot {
  const tasks: MetricsTask[] = [];
  const runs: MetricsRun[] = [];
  const sourceCounts = new Map<Source, number>();
  for (let day = dailyIntake.length - 1; day >= 0; day--) {
    const count = dailyIntake[day];
    const lintTasks = Math.min(5, Math.ceil(count / 4));
    runs.push(...discoveryRuns(day, lintTasks));
    for (let slot = 0; slot < count; slot++) {
      const index = tasks.length;
      const source = intakeFor(slot, lintTasks, day, index);
      const sequence = sourceCounts.get(source) ?? 0;
      sourceCounts.set(source, sequence + 1);
      const [label, template] = sources[source];
      const area = areas[sequence % areas.length];
      const feature = features[Math.floor(sequence / areas.length) % features.length];
      const created = creationMinute(source, slot, count);
      const task: MetricsTask = {
        id: `RF-${110 + index}`,
        title: template.replace("$", `${area} ${feature}`),
        labels: label === "Dependencies" ? [label, "Security"] : [label],
        createdAt: timestamp(day, created),
        owner: sampleOwner(index),
        source,
      };
      tasks.push(task);
      addTaskRuns(task, source, runs, { index, day, created });
    }
  }
  const pullRequests = samplePullRequests(tasks, runs);
  return { asOf, tasks, runs: runs.map(withModel), pullRequests, outcomes: sampleOutcomes(tasks, pullRequests) };
}

type TaskTiming = { index: number; day: number; created: number };

function addTaskRuns(task: MetricsTask, source: Source, runs: MetricsRun[], timing: TaskTiming) {
  const { index, day, created } = timing;
  const at = (minute: number) => timestamp(day, minute);
  const record: RecordRun = (automation, minute, model, compute, failure) => {
    const finishedAt = at(minute);
    if (finishedAt.slice(0, 10) > asOf) return;
    const scale = 0.4 + ((index * 17 + runs.length * 37) % 121) / 100;
    runs.push({
      id: `run-${2100 + runs.length}`,
      taskId: task.id,
      automation,
      finishedAt,
      modelCents: Math.round(model * scale),
      computeCents: compute,
      failure,
    });
  };
  startTask(task, source, record, timing);
  if (task.rejectedAt || task.waitingFor) return;
  // A longer review queue in the last week lifts the median above the monthly figure.
  const duration = day >= 10 && day < 30 ? 180 + ((index * 137) % 2070) : 420 + ((index * 137) % 3900);
  const end = created + duration;
  verify(record, index, day, created + 35, end);
  if (at(end).slice(0, 10) > asOf) {
    task.waitingFor = index % 3 === 0 ? "Waiting for CI checks" : "Waiting for a pull request review";
    return;
  }
  record("PR Closure", end, 0, 0);
  closeTask(task, source, index, day, end);
}

function startTask(task: MetricsTask, source: Source, record: RecordRun, { index, day, created }: TaskTiming) {
  const at = (minute: number) => timestamp(day, minute);
  if (source === "GitHub issues" || source === "Sentry exceptions" || source === "Dependabot alerts") {
    record(source, created, 0, 0);
  }
  if (source === "Fix main CI failures") record(source, created, 26, 1);
  task.startedAt = at(created + 1);
  if (source === "Import new pull requests into Verify") {
    record(source, created, 0, 0);
  } else {
    record("Backlog", created + 5, 11, 1);
    if (day < 10 && index % 9 === 0) {
      if (index % 2 === 0 && at(created + 70).slice(0, 10) <= asOf) {
        task.startedAt = undefined;
        task.rejectedAt = at(created + 70);
        task.runningMinutes = 5;
        return;
      }
      task.waitingFor = "Waiting for plan approval";
      return;
    }
    if (index % 23 === 0) record("Implement", created + 16, 38, 2, "The build timed out.");
    record("Implement", created + 30, 83, 3);
  }
}

function closeTask(task: MetricsTask, source: Source, index: number, day: number, end: number) {
  const at = (minute: number) => timestamp(day, minute);
  const outcome = (index * 23) % 100;
  // Approximate the workspace's ten-minute median active time independently of PR wait time.
  task.runningMinutes = 4 + ((index * 7 + day) % 13);
  if (outcome < 3) {
    task.failedAt = at(end);
    return;
  }
  const rejectionThreshold = source === "GitHub issues" ? 14 : source === "ESLint AutoFix" ? 42 : 27;
  if (outcome < rejectionThreshold) {
    task.rejectedAt = at(end);
    return;
  }
  task.completedAt = at(end);
  task.evidence = `PR #${3900 + index} merged`;
  if (index % 31 === 0) {
    task.previousCompletion = { completedAt: at(end - 65), reopenedAt: at(end - 45) };
  }
}

// The preview has one tracked PR per task that reached verification. Review
// decisions and reverts are illustrative events, separate from run status.
function samplePullRequests(tasks: MetricsTask[], runs: MetricsRun[]) {
  const reviews = new Map<string, string>();
  for (const run of runs) {
    if (run.taskId && run.automation === "Review pull request" && !run.failure && !reviews.has(run.taskId)) {
      reviews.set(run.taskId, run.finishedAt);
    }
  }
  const prs: MetricsPullRequest[] = [];
  tasks.forEach((task, index) => {
    if (!task.startedAt || task.waitingFor === "Waiting for plan approval") return;
    const after = (minutes: number) => new Date(Date.parse(task.createdAt) + minutes * 60_000).toISOString();
    const imported = task.source === "Import new pull requests into Verify";
    const pr: MetricsPullRequest = {
      taskId: task.id,
      origin: imported ? "imported" : "workspace",
      openedAt: after(imported ? -15 : 30),
      reviewedByWorkspaceAt: reviews.get(task.id),
      mergedAt: task.completedAt,
      closedUnmergedAt: task.rejectedAt ?? task.failedAt,
    };
    if (index % 9 !== 0) {
      pr.firstHumanReviewAt = after(45 + ((index * 47) % 67));
      task.firstReview = {
        at: pr.firstHumanReviewAt,
        decision: index % 5 === 0 || task.rejectedAt ? "changes_requested" : "accepted",
      };
    }
    if (pr.mergedAt && index % 43 === 0) {
      pr.revertedAt = new Date(Date.parse(pr.mergedAt) + 8 * 3600_000).toISOString();
    }
    prs.push(pr);
  });
  return prs;
}

// Illustrative confirmations for this workspace only. Some merged changes
// have no follow-up signal, and an individual change can fix several findings.
function sampleOutcomes(tasks: MetricsTask[], requests: MetricsPullRequest[]): WorkspaceOutcome[] {
  const bugs: WorkspaceOutcome = {
    name: "Bugs fixed",
    icon: "bug",
    sources: ["GitHub issues", "Sentry exceptions"],
    description: "Linked bugs closed in GitHub or resolved in Sentry after a merge.",
    records: [],
  };
  const security: WorkspaceOutcome = {
    name: "Security findings resolved",
    icon: "shield",
    sources: ["CloudFlare security audit", "Dependabot alerts"],
    description: "Alerts that Dependabot or a follow-up security scan confirmed as fixed.",
    records: [],
  };
  const lint: WorkspaceOutcome = {
    name: "Lint errors fixed",
    icon: "code",
    sources: ["ESLint AutoFix"],
    description: "Individual errors cleared by a follow-up ESLint check.",
    records: [],
  };
  const merged = new Map(
    requests.filter((pr) => pr.origin === "workspace" && pr.mergedAt && !pr.revertedAt).map((pr) => [pr.taskId, pr]),
  );
  tasks.forEach((task, index) => {
    const pr = merged.get(task.id);
    if (!pr?.mergedAt || index % 6 === 1) return;
    const at = new Date(Date.parse(pr.mergedAt) + (5 + ((index * 17) % 210)) * 60_000).toISOString();
    const record = { taskId: task.id, at };
    switch (task.source) {
      case "GitHub issues":
        bugs.records.push({ ...record, evidence: `GitHub issue #${2400 + index} closed` });
        break;
      case "Sentry exceptions":
        bugs.records.push({ ...record, evidence: `Sentry SP-${290 + index} resolved` });
        break;
      case "Dependabot alerts":
        security.records.push({ ...record, evidence: `Dependabot alert #${60 + index} fixed` });
        break;
      case "CloudFlare security audit":
        security.records.push({ ...record, evidence: `Audit finding #${index + 1} cleared` });
        break;
      case "ESLint AutoFix":
        for (let issue = 0; issue < 1 + ((index * 13) % 6); issue++) {
          lint.records.push({ ...record, evidence: `ESLint finding #${index * 6 + issue + 1} cleared` });
        }
    }
  });
  return [bugs, security, lint];
}

export const exampleMetrics: MetricsSnapshot = buildWorkspace();

function securityScan(daysAgo: number) {
  return {
    id: `scan-${daysAgo}`,
    automation: "Security scan",
    finishedAt: timestamp(daysAgo, 375),
    modelCents: 21 + ((daysAgo * 17) % 73),
    computeCents: 8 + ((daysAgo * 11) % 29),
    summary: `Checked ${124 + Math.floor((59 - daysAgo) / 6)} packages. No new vulnerabilities. No tasks created.`,
  };
}

function scheduledScans(daysAgo: number) {
  const scans = [securityScan(daysAgo)];
  if (daysAgo % 3 === 0) {
    scans.push({
      id: `licenses-${daysAgo}`,
      automation: "Review licenses",
      finishedAt: timestamp(daysAgo, 810),
      modelCents: 37 + (daysAgo % 5) * 11,
      computeCents: 19,
      summary: "All 24 dependencies use approved licenses. No tasks created.",
    });
  }
  if (daysAgo % 7 === 0) {
    scans.push({
      id: `secrets-${daysAgo}`,
      automation: "Check for exposed keys",
      finishedAt: timestamp(daysAgo, 1120),
      modelCents: 64 + (daysAgo % 9) * 7,
      computeCents: 41,
      summary: "Checked 16 repositories. No exposed keys found.",
    });
  }
  return scans;
}

export const scansOnlyMetrics: MetricsSnapshot = {
  asOf,
  tasks: [],
  runs: dailyIntake.flatMap((_, index) => scheduledScans(index)).map(withModel),
};
