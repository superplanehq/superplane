import { QueryClient } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import type { CanvasesCanvasNodeExecution } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { useNodeExecutionStore } from "./nodeExecutionStore";

const nodeId = "node-1";

function execution(overrides: Partial<CanvasesCanvasNodeExecution>): CanvasesCanvasNodeExecution {
  return {
    id: "execution-1",
    nodeId,
    ...overrides,
  };
}

describe.each(["loadNodeData", "refetchNodeData"] as const)("nodeExecutionStore.%s", (action) => {
  const store = useNodeExecutionStore.getState();
  const canvasId = "canvas-1";
  const nodePath = `/api/v1/canvases/${canvasId}/nodes/${nodeId}`;
  const events = [{ id: "event-1", nodeId }];
  const executions = [execution({ state: "STATE_FINISHED" })];
  const queueItems = [{ id: "queue-item-1" }];
  const responses = new Map<string, object>([
    [`${nodePath}/events`, { events, totalCount: 12 }],
    [`${nodePath}/executions?limit=10`, { executions, totalCount: 24 }],
    [`${nodePath}/queue`, { items: queueItems, totalCount: 5 }],
  ]);
  let queryClient: QueryClient;
  let previousConfig: ReturnType<typeof client.getConfig>;
  let requests: string[];
  let rejectFetch: boolean;

  beforeEach(() => {
    store.clear();
    queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    previousConfig = client.getConfig();
    requests = [];
    rejectFetch = false;
    client.setConfig({
      baseUrl: "http://localhost",
      fetch: async (input) => {
        const url = new URL(input instanceof Request ? input.url : input);
        const path = url.pathname + url.search;
        requests.push(path);
        if (rejectFetch) throw new Error("Request failed");
        return Response.json(responses.get(path) ?? {}, { status: responses.has(path) ? 200 : 404 });
      },
    });
  });

  afterEach(() => {
    queryClient.clear();
    client.setConfig({ ...previousConfig, fetch: previousConfig.fetch });
  });

  it("loads only event history for a trigger", async () => {
    const pending = store[action](canvasId, nodeId, "TYPE_TRIGGER", queryClient);
    expect(store.getNodeData(nodeId).isLoading).toBe(true);
    await pending;

    expect(requests).toEqual([`${nodePath}/events`]);
    expect(store.getNodeData(nodeId)).toEqual({
      events,
      executions: [],
      queueItems: [],
      totalInHistoryCount: 12,
      totalInQueueCount: 0,
      isLoading: false,
      isLoaded: true,
    });
  });

  it("loads execution history and queue items for a component", async () => {
    await store[action](canvasId, nodeId, "TYPE_COMPONENT", queryClient);

    expect(requests.sort()).toEqual([`${nodePath}/executions?limit=10`, `${nodePath}/queue`]);
    expect(store.getNodeData(nodeId)).toEqual({
      events: [],
      executions,
      queueItems,
      totalInHistoryCount: 24,
      totalInQueueCount: 5,
      isLoading: false,
      isLoaded: true,
    });
  });

  it.each(["initial load", "refresh"])("clears loading and keeps prior data after a failed %s", async (attempt) => {
    if (attempt === "refresh") await store[action](canvasId, nodeId, "TYPE_TRIGGER", queryClient);
    const priorData = store.getNodeData(nodeId);
    requests = [];
    rejectFetch = true;

    const pending = store[action](canvasId, nodeId, "TYPE_TRIGGER", queryClient);
    expect(store.getNodeData(nodeId).isLoading).toBe(true);
    await pending;

    expect(requests).toEqual([`${nodePath}/events`]);
    expect(store.getNodeData(nodeId)).toEqual(priorData);
  });
});

describe("nodeExecutionStore.updateNodeExecution", () => {
  beforeEach(() => {
    useNodeExecutionStore.getState().clear();
  });

  it("keeps the finished state when a stale started event arrives out of order", () => {
    const store = useNodeExecutionStore.getState();

    store.updateNodeExecution(
      nodeId,
      execution({ state: "STATE_FINISHED", result: "RESULT_PASSED", updatedAt: "2026-06-01T12:00:01.000Z" }),
    );

    // Late "started" event for the same execution (older updatedAt) must not
    // downgrade the node back to a running state.
    store.updateNodeExecution(nodeId, execution({ state: "STATE_STARTED", updatedAt: "2026-06-01T12:00:00.000Z" }));

    const data = useNodeExecutionStore.getState().getNodeData(nodeId);
    expect(data.executions).toHaveLength(1);
    expect(data.executions[0].state).toBe("STATE_FINISHED");
  });

  it("applies a newer state update", () => {
    const store = useNodeExecutionStore.getState();

    store.updateNodeExecution(nodeId, execution({ state: "STATE_STARTED", updatedAt: "2026-06-01T12:00:00.000Z" }));
    store.updateNodeExecution(
      nodeId,
      execution({ state: "STATE_FINISHED", result: "RESULT_PASSED", updatedAt: "2026-06-01T12:00:01.000Z" }),
    );

    const data = useNodeExecutionStore.getState().getNodeData(nodeId);
    expect(data.executions).toHaveLength(1);
    expect(data.executions[0].state).toBe("STATE_FINISHED");
  });

  it("prepends a different execution rather than replacing", () => {
    const store = useNodeExecutionStore.getState();

    store.updateNodeExecution(
      nodeId,
      execution({ id: "execution-1", state: "STATE_FINISHED", updatedAt: "2026-06-01T12:00:00.000Z" }),
    );
    store.updateNodeExecution(
      nodeId,
      execution({ id: "execution-2", state: "STATE_STARTED", updatedAt: "2026-06-01T12:01:00.000Z" }),
    );

    const data = useNodeExecutionStore.getState().getNodeData(nodeId);
    expect(data.executions.map((e) => e.id)).toEqual(["execution-2", "execution-1"]);
  });
});
