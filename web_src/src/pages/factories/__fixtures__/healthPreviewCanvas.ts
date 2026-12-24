import type { CanvasesCanvasRun, CanvasesCanvasSpec } from "@/api-client";
import type { CanvasAppFixture } from "@/pages/app/__fixtures__/handlers";
import type { MetricsSnapshot } from "../pages/metrics/metricsReport";
import { factoryOwnedCanvasFixture } from "./factoryOwnedCanvasFixture";
import { simpleFactoryRunOnRunTrigger } from "./simpleFactoryRunCanvas";

// The story harness serves one canvas. Prepare it before the router opens the selected run.
export function selectHealthRun(fixture: CanvasAppFixture, snapshot: MetricsSnapshot, runId: string) {
  const sample = snapshot.runs.find((run) => run.id === runId);
  if (!sample?.automationId) return;

  const task = snapshot.tasks.find((item) => item.id === sample.taskId);
  const createdAt = new Date(Date.parse(sample.finishedAt) - 60_000).toISOString();
  const result = sample.failure ? "RESULT_FAILED" : "RESULT_PASSED";
  const run: CanvasesCanvasRun = {
    id: runId,
    canvasId: sample.automationId,
    nodeId: "on-run",
    rootEvent: { id: runId, nodeId: "on-run", createdAt, customName: task?.title ?? sample.automation },
    task: task && { id: task.id, key: task.id, title: task.title },
    state: "STATE_FINISHED",
    result,
    createdAt,
    updatedAt: sample.finishedAt,
    finishedAt: sample.finishedAt,
    costCents: String(sample.modelCents + sample.computeCents),
    errors: sample.failure ? [sample.failure] : [],
    executions: [
      {
        id: `exec-${runId}`,
        nodeId: "action",
        state: "STATE_FINISHED",
        result,
        createdAt,
        updatedAt: sample.finishedAt,
      },
    ],
  };
  const spec: CanvasesCanvasSpec = {
    nodes: [
      { id: "on-run", name: "On Run", component: "onRun", type: "TYPE_TRIGGER", position: { x: 0, y: 0 } },
      {
        id: "action",
        name: sample.automation,
        component: "runnerBash",
        type: "TYPE_ACTION",
        position: { x: 440, y: 0 },
      },
    ],
    edges: [{ sourceId: "on-run", targetId: "action", channel: "default" }],
  };
  const canvas = { spec, status: {} };
  const app = { id: sample.automationId, name: sample.automation };
  const selected = factoryOwnedCanvasFixture(app, {
    canvas: { canvas },
    triggers: { triggers: [simpleFactoryRunOnRunTrigger()] },
    runs: { runs: [run] },
    runDetail: { run },
    executionsByEventId: { [runId]: { executions: run.executions } },
  });
  Object.assign(fixture, selected);
}
