import type { FactoriesFactoryStageRun } from "@/api-client";
import { FEATURE_FACTORY_STAGE_RUNS } from "@/lib/experimentalFeatures";
import { http, HttpResponse } from "msw";

function manualLifecycleRun(scene: number, now: number): FactoriesFactoryStageRun {
  const tasks = [
    {
      id: "task-1",
      number: "42",
      title: "Remove unused imports in the board filters",
      stageKey: "backlog",
      createdAt: new Date(now - 30000).toISOString(),
    },
  ];
  if (scene >= 13)
    tasks.push({
      id: "task-2",
      number: "43",
      title: "Fix hook dependencies in the task sidebar",
      stageKey: "backlog",
      createdAt: new Date(now - 10000).toISOString(),
    });
  const finished = [6, 7, 8, 9, 12, 15].includes(scene);
  const manual: FactoriesFactoryStageRun = {
    run: {
      id: "manual",
      canvasId: "eslint",
      versionId: "version",
      state: finished ? "STATE_FINISHED" : "STATE_STARTED",
      result: finished ? "RESULT_PASSED" : "RESULT_UNKNOWN",
      createdAt: new Date(now - 124000).toISOString(),
      finishedAt: finished ? new Date(now).toISOString() : undefined,
      rootEvent: { id: "event", createdAt: new Date(now - 124000).toISOString() },
      executions:
        scene === 2
          ? []
          : [
              {
                id: "step",
                nodeId: "automation",
                state: finished ? "STATE_FINISHED" : "STATE_STARTED",
                result: finished ? "RESULT_PASSED" : "RESULT_UNKNOWN",
                createdAt: new Date(now - 120000).toISOString(),
              },
            ],
    },
    automationName: "ESLint AutoFix",
    stageKey: "backlog",
    stageName: "Backlog",
    trigger: "Manual",
    initiatorId: "me",
    initiatorName: "Pedro",
    status: scene === 2 ? "queued" : finished ? "completed" : "running",
    createdTasks: scene >= 5 ? tasks : [],
    taskOutcome: scene >= 5 ? "created" : "unknown",
  };
  return manual;
}

function stepsStartedAt(run: FactoriesFactoryStageRun, createdAt: string) {
  return run.run?.executions?.map((step) => ({ ...step, createdAt }));
}

export function lifecycleRuns(scene: number): FactoriesFactoryStageRun[] {
  const now = Date.now();
  const manual = manualLifecycleRun(scene, now);
  const finished = manual.run?.state === "STATE_FINISHED";
  const scheduled: FactoriesFactoryStageRun = {
    ...manual,
    run: {
      ...manual.run,
      id: "scheduled",
      createdAt: new Date(now - 64000).toISOString(),
      executions: stepsStartedAt(manual, new Date(now - 60000).toISOString()),
    },
    trigger: "Scheduled",
    initiatorId: "",
    initiatorName: "",
    createdTasks: [],
    taskOutcome: finished ? "no-task" : "unknown",
    outcomeSummary: finished ? "ESLint found no issues in the files it checked." : "",
  };
  const failed: FactoriesFactoryStageRun = {
    ...manual,
    automationName: "E2E Pruner",
    run: {
      ...manual.run,
      id: "failed",
      canvasId: "pruner",
      createdAt: new Date(now - 52000).toISOString(),
      errors: finished ? ["Repository checkout timed out. The test scan did not start."] : [],
      result: finished ? "RESULT_FAILED" : "RESULT_UNKNOWN",
    },
    initiatorId: "ana",
    initiatorName: "Ana",
    createdTasks: [],
    taskOutcome: "unknown",
    status: finished ? "failed" : "running",
  };
  if (finished && failed.run)
    failed.run.executions = [
      {
        id: "checkout",
        nodeId: "automation",
        state: "STATE_FINISHED",
        result: "RESULT_FAILED",
        createdAt: failed.run.createdAt,
      },
    ];
  if (scene === 1) return [];
  if (scene === 2 || scene === 13 || scene === 14) return [manual];
  const runs = [manual, scheduled, failed];
  if (scene === 10 || scene === 11) return busyLifecycleRuns(runs, scheduled, now);
  return runs;
}

export function lifecycleHandlers(scene: number) {
  const runs = lifecycleRuns(scene);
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
    http.get("*/api/v1/me", () => HttpResponse.json({ user: { id: "me", name: "Pedro" } })),
    http.post("*/api/v1/factories/:factoryId/custom-automations/:automationRun", () => {
      const queued = lifecycleRuns(2)[0];
      if (!runs.some((run) => run.run?.id === queued.run?.id)) runs.push(queued);
      return HttpResponse.json({ runId: queued.run?.id });
    }),
    http.get("*/api/v1/factories/:factoryId/stage-runs/summary", () => {
      const active = runs
        .filter((run) => run.run?.state !== "STATE_FINISHED")
        .sort((a, b) => Date.parse(a.run!.createdAt!) - Date.parse(b.run!.createdAt!));
      return HttpResponse.json({
        stages: active.length ? [{ stageKey: "backlog", activeCount: active.length, runs: active.slice(0, 3) }] : [],
      });
    }),
    http.get("*/api/v1/factories/:factoryId/stage-runs", ({ request }) => {
      const url = new URL(request.url);
      const status = url.searchParams.get("status");
      const automation = url.searchParams.get("automationId");
      const search = (url.searchParams.get("search") || "").toLowerCase();
      const filtered = runs.filter((run) => {
        if (status === "active" && run.run?.state === "STATE_FINISHED") return false;
        if (status && !["active", "all"].includes(status) && status !== run.status) return false;
        return (!automation || run.run?.canvasId === automation) && run.automationName?.toLowerCase().includes(search);
      });
      const automations = [
        ...new Map(
          runs.map((run) => [run.run?.canvasId, { id: run.run?.canvasId, name: run.automationName }]),
        ).values(),
      ];
      const newestFirst = [...filtered].sort((a, b) => Date.parse(b.run!.createdAt!) - Date.parse(a.run!.createdAt!));
      return HttpResponse.json({ runs: newestFirst, totalCount: filtered.length, automations });
    }),
    http.get("*/api/v1/factories/:factoryId/stage-runs/:runId", ({ params }) =>
      HttpResponse.json({ run: runs.find((run) => run.run?.id === params.runId) }),
    ),
    http.get("*/api/v1/canvases/:canvasId/versions/:versionId", () =>
      HttpResponse.json({
        version: {
          spec: {
            nodes: [
              {
                id: "automation",
                name: scene === 8 ? "Check out repository" : "Run automation",
                component: "runner.run",
              },
            ],
          },
        },
      }),
    ),
  ];
}

function busyLifecycleRuns(runs: FactoriesFactoryStageRun[], scheduled: FactoriesFactoryStageRun, now: number) {
  for (let index = 3; index < 8; index++)
    runs.push({
      ...scheduled,
      run: {
        ...scheduled.run,
        id: `scheduled-${index}`,
        createdAt: new Date(now - (index + 1) * 60000).toISOString(),
      },
      automationName: index % 2 ? "CloudFlare security audit" : "E2E Pruner",
    });

  return runs;
}
