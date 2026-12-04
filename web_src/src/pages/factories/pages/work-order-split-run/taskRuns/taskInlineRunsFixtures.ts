import { http, HttpResponse } from "msw";
import type { FactoriesFactoryStageRun } from "@/api-client";
import { FEATURE_FACTORY_STAGE_RUNS } from "@/lib/experimentalFeatures";

export type TaskInlineRunsScene = 1 | 2 | 3 | 4 | 5 | 6;

type RunSeed = {
  id: string;
  stageKey: string;
  automationName: string;
  customName: string;
  minutesAgo: number;
  status?: "completed" | "running" | "failed";
};

function taskRun({ id, stageKey, automationName, customName, minutesAgo, status = "completed" }: RunSeed) {
  const createdAt = new Date(Date.now() - minutesAgo * 60_000).toISOString();
  const run: FactoriesFactoryStageRun = {
    stageKey,
    automationName,
    trigger: "Webhook",
    status,
    workOrderId: "task-104",
    run: {
      id,
      canvasId: `${id}-app`,
      versionId: `${id}-version`,
      createdAt,
      state: status === "running" ? "STATE_STARTED" : "STATE_FINISHED",
      finishedAt: status === "running" ? undefined : new Date(Date.parse(createdAt) + 91_000).toISOString(),
      rootEvent: { id: `${id}-event`, nodeId: "on-webhook", customName },
      executions: [],
    },
  };
  if (status !== "failed") return run;
  run.run!.executions = [
    {
      id: `${id}-deploy`,
      nodeId: "deploy-preview",
      componentName: "runnerCodex",
      result: "RESULT_FAILED",
      resultMessage: "No preview URL was returned for deployment 202.",
      createdAt,
      updatedAt: createdAt,
    },
  ];
  return run;
}

const acknowledgment: FactoriesFactoryStageRun = {
  ...taskRun({
    id: "comment-run",
    stageKey: "backlog",
    automationName: "Comment on GitHub issue",
    customName: "Issue #12",
    minutesAgo: 95,
  }),
  githubCommentUrl: "https://github.com/acme/payments/issues/12#issuecomment-1",
  githubCommentAt: new Date(Date.now() - 95 * 60_000).toISOString(),
};

function contextRun(id: string, customName: string, minutesAgo: number, status?: RunSeed["status"]) {
  return taskRun({
    id,
    stageKey: "backlog",
    automationName: "Refresh support context",
    customName,
    minutesAgo,
    status,
  });
}

function previewRun(id: string, customName: string, minutesAgo: number, status?: RunSeed["status"]) {
  return taskRun({ id, stageKey: "verify", automationName: "Preview deployment", customName, minutesAgo, status });
}

const backlogHistory = [
  acknowledgment,
  contextRun("context-7820", "Webhook #7820", 90),
  contextRun("context-7821", "Webhook #7821", 85),
  contextRun("context-7822", "Webhook #7822", 80),
];

export function taskInlineRuns(scene: TaskInlineRunsScene): FactoriesFactoryStageRun[] {
  if (scene === 1) return [acknowledgment];
  if (scene === 2) return [acknowledgment, contextRun("context-7820", "Webhook #7820", 1, "running")];
  if (scene === 3) {
    return [
      acknowledgment,
      contextRun("context-7820", "Webhook #7820", 4),
      contextRun("context-7821", "Webhook #7821", 1, "running"),
    ];
  }
  const ticket = taskRun({
    id: "ticket-814",
    stageKey: "phase-0",
    automationName: "Sync support ticket",
    customName: "Ticket 814",
    minutesAgo: scene === 4 ? 1 : 40,
    status: scene === 4 ? "running" : "completed",
  });
  if (scene === 4) return [...backlogHistory, ticket];
  const failed = scene === 6;
  return [
    ...(failed ? backlogHistory : backlogHistory.slice(0, 2)),
    ticket,
    previewRun("preview-201", "Preview 201", 6),
    previewRun("preview-202", "Preview 202", 4, failed ? "failed" : "running"),
  ];
}

export function taskInlineRunsHandlers(scene: TaskInlineRunsScene) {
  const runs = taskInlineRuns(scene);
  return [
    http.get("*/account/experimental-features", () =>
      HttpResponse.json({
        features: [{ id: FEATURE_FACTORY_STAGE_RUNS, label: "Stage board redesign", released: false }],
      }),
    ),
    http.get("*/api/v1/organizations/:organizationId", () =>
      HttpResponse.json({
        organization: { metadata: { id: "org" }, spec: { enabledExperimentalFeatures: [FEATURE_FACTORY_STAGE_RUNS] } },
      }),
    ),
    http.get("*/api/v1/me", () => HttpResponse.json({ user: { id: "me", name: "Alex" } })),
    http.get("*/api/v1/factories/:factoryId/stage-runs", () => HttpResponse.json({ runs, totalCount: runs.length })),
    http.get("*/api/v1/canvases/:canvasId/versions/:versionId", () =>
      HttpResponse.json({ version: { spec: { nodes: [{ id: "deploy-preview", name: "Deploy preview" }] } } }),
    ),
    http.get("*/api/v1/actions/:name", () => HttpResponse.json({ action: { label: "Run Codex Agent" } })),
    http.post("*/api/v1/canvases/:canvasId/triggers/:nodeId/events/:eventId/reemit", () => {
      const retry = previewRun("preview-202-retry", "Preview 202", 0, "running");
      if (!runs.some((run) => run.run?.id === retry.run?.id)) runs.push(retry);
      return HttpResponse.json({ eventId: "preview-202-retry-event" });
    }),
  ];
}
