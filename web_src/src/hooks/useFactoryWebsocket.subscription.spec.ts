import * as apiClient from "@/api-client";
import { QueryClient, QueryClientProvider, useQueries } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "bun:test";
import { createElement, type ReactNode } from "react";
import { factoryOwnerEligibilityKey } from "./useFactoryOwnerEligibility";
import { factoryLineRunnerModelsQueryKey } from "./useFactoryLineRunnerModels";
import { selectableLLMModelsQueryKey } from "./useSelectableLLMModels";
import { factoryCodexConnectionKey } from "@/pages/factories/pages/onboarding/useFactoryCodexConnection";
import { claudeConnectionKey } from "@/pages/factories/claude/useClaudeConnection";
import { meKeys } from "./useMe";
import { factoryQueryKeys } from "./useFactoryData";
import { factoryLLMModelsQueryKey } from "./useLLMModelAllowlists";
import { canvasKeys } from "./useCanvasData";

const { useWebSocketMock } = vi.hoisted(() => ({
  useWebSocketMock: vi.fn(),
}));

vi.mock("@/lib/reactUseWebsocket", () => ({
  useWebSocket: useWebSocketMock,
}));

import { useFactoryWebsocket } from "./useFactoryWebsocket";

afterEach(() => {
  vi.restoreAllMocks();
});

function lastCall() {
  const call = useWebSocketMock.mock.calls.at(-1);
  if (!call) throw new Error("useWebSocket was not invoked");
  return call;
}

async function emit(payload: unknown) {
  const [, options] = lastCall();
  const onMessage = options.onMessage as (event: MessageEvent<unknown>) => void;
  await act(async () => {
    onMessage(new MessageEvent("message", { data: JSON.stringify(payload) }));
  });
}

describe("useFactoryWebsocket subscription recovery", () => {
  it("refreshes task and catalog data only in the workspace where a label was deleted", async () => {
    const client = new QueryClient();
    const keys = (factoryId: string) => [
      factoryQueryKeys.taskLabels("org", factoryId),
      factoryQueryKeys.workOrdersPage("org", factoryId, ["STATE_DRAFT"]),
      factoryQueryKeys.workOrders("org", factoryId),
      factoryQueryKeys.historicalWorkOrders("org", factoryId),
      factoryQueryKeys.workOrderDetail("org", factoryId, "task"),
    ];
    for (const key of [...keys("workspace"), ...keys("other")]) client.setQueryData(key, []);
    renderHook(() => useFactoryWebsocket("org", "workspace"), {
      wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
    });
    await emit({ event: "work_order_updated", payload: { factoryId: "workspace", reason: "task_label.deleted" } });
    for (const key of keys("workspace")) expect(client.getQueryState(key)?.isInvalidated).toBe(true);
    for (const key of keys("other")) expect(client.getQueryState(key)?.isInvalidated).toBe(false);
  });

  it("refreshes the workspace catalog and a numbered detail after an agent labels an unloaded task", async () => {
    const queryClient = new QueryClient();
    renderHook(() => useFactoryWebsocket("org-1", "factory-1"), {
      wrapper: ({ children }: { children: ReactNode }) =>
        createElement(QueryClientProvider, { client: queryClient }, children),
    });
    const catalog = factoryQueryKeys.taskLabels("org-1", "factory-1");
    const detail = factoryQueryKeys.workOrderDetail("org-1", "factory-1", "42");
    const page = factoryQueryKeys.workOrdersPage("org-1", "factory-1", ["STATE_DRAFT"], { labelIds: ["old"] });
    const old = { id: "order-1", number: "42", labelsRevision: "1", labels: [{ id: "old" }] };
    const changed: apiClient.FactoriesWorkOrder = {
      ...old,
      state: "STATE_DRAFT",
      labelsRevision: "2",
      labels: [{ id: "new" }],
    };
    queryClient.setQueryData(catalog, old.labels);
    queryClient.setQueryData(detail, old);
    queryClient.setQueryData(page, {
      pageParams: [undefined],
      pages: [{ orders: [{ id: "other" }], hasNextPage: true, totalCount: 20 }],
    });
    const response = { data: { order: changed } } as Awaited<ReturnType<typeof apiClient.factoriesDescribeWorkOrder>>;
    vi.spyOn(apiClient, "factoriesDescribeWorkOrder").mockResolvedValue(response);
    await emit({
      event: "work_order_updated",
      payload: { factoryId: "factory-1", orderId: old.id, reason: "order.labels.updated" },
    });
    expect(queryClient.getQueryState(catalog)?.isInvalidated).toBe(true);
    expect(queryClient.getQueryState(page)?.isInvalidated).toBe(true);
    expect(queryClient.getQueryData(detail)).toMatchObject(changed);
  });

  it.each(["codex_connection", "claude_connection", "reconnect"])(
    "refreshes mounted subscription queries on %s",
    async (trigger) => {
      const queryClient = new QueryClient();
      const scopedKeys = (organizationId: string, factoryId: string) => [
        factoryOwnerEligibilityKey(organizationId, factoryId, "order-1", "member-1"),
        factoryLineRunnerModelsQueryKey(organizationId, factoryId, "hotfix", { orderId: "order-1" }),
        selectableLLMModelsQueryKey(organizationId, factoryId, "", { orderId: "order-1" }),
        ...(trigger === "codex_connection"
          ? []
          : [
              claudeConnectionKey(organizationId, "member-1"),
              ["factories", organizationId, factoryId, "claude-usage"],
            ]),
        ...(trigger === "claude_connection"
          ? []
          : [
              factoryCodexConnectionKey(organizationId, factoryId, "member-1"),
              ["factories", organizationId, factoryId, "codex-usage"],
            ]),
        factoryLLMModelsQueryKey(organizationId, factoryId, "openai", "subscription"),
        ...(trigger === "reconnect" ? [factoryQueryKeys.detail(organizationId, factoryId)] : []),
      ];
      const currentKeys = [
        ...scopedKeys("org-1", "factory-1"),
        ...(trigger === "claude_connection" ? [] : [meKeys.me("org-1"), ["me", "org-1", "codex-usage", "member-1"]]),
      ];
      const unrelatedKeys = [
        ...scopedKeys("org-1", "other-factory").filter(
          (key) => key[0] !== "factory-codex-connection" && key[0] !== "claude-connection",
        ),
        ...scopedKeys("other-org", "factory-1"),
        meKeys.me("other-org"),
        ["me", "other-org", "codex-usage", "member-1"],
      ];
      const queryFns = [...currentKeys, ...unrelatedKeys].map(() => vi.fn().mockResolvedValue("updated"));
      const { unmount } = renderHook(
        () => {
          useFactoryWebsocket("org-1", "factory-1");
          return useQueries({
            queries: [...currentKeys, ...unrelatedKeys].map((queryKey, index) => ({
              queryKey,
              queryFn: queryFns[index],
              initialData: "cached",
              staleTime: Infinity,
            })),
          });
        },
        {
          wrapper: ({ children }: { children: ReactNode }) =>
            createElement(QueryClientProvider, { client: queryClient }, children),
        },
      );
      const onOpen = lastCall()[1].onOpen as () => void;
      act(() => onOpen());
      expect(queryFns.every((queryFn) => queryFn.mock.calls.length === 0)).toBe(true);

      if (trigger === "reconnect") {
        act(() => onOpen());
      } else {
        await emit({ event: "work_order_updated", payload: { factoryId: "other-factory", reason: trigger } });
        expect(queryFns.every((queryFn) => queryFn.mock.calls.length === 0)).toBe(true);
        await emit({ event: "work_order_updated", payload: { factoryId: "factory-1", reason: trigger } });
      }

      await waitFor(() => {
        for (const key of currentKeys) expect(queryClient.getQueryData(key)).toBe("updated");
      });
      for (const key of unrelatedKeys) expect(queryClient.getQueryData(key)).toBe("cached");
      unmount();
    },
  );
});

describe("useFactoryWebsocket workspace model policy", () => {
  it.each(["model event", "reconnect"])(
    "refreshes mounted settings, automation source, and pickers on %s",
    async (trigger) => {
      const queryClient = new QueryClient();
      const keys = (factoryId: string) => [
        factoryLLMModelsQueryKey("org-1", factoryId, "openai", "subscription"),
        factoryLLMModelsQueryKey("org-1", factoryId, "anthropic", "hosted"),
        factoryLineRunnerModelsQueryKey("org-1", factoryId, "hotfix"),
        selectableLLMModelsQueryKey("org-1", factoryId),
      ];
      const currentKeys = keys("factory-1");
      const unrelatedKeys = keys("other-factory");
      const { unmount } = renderHook(
        () => {
          useFactoryWebsocket("org-1", "factory-1");
          useQueries({
            queries: ["factory-1", "other-factory"].map((factoryId) => ({
              queryKey: canvasKeys.detail("org-1", `${factoryId}-backlog`),
              initialData: { metadata: { factoryId }, component: "runnerSuperPlane" },
              queryFn: async () => ({ metadata: { factoryId }, component: "runnerCodex" }),
              staleTime: Infinity,
            })),
          });
          return useQueries({
            queries: [...currentKeys, ...unrelatedKeys].map((queryKey) => ({
              queryKey,
              queryFn: async () => "updated",
              initialData: "cached",
              staleTime: Infinity,
            })),
          });
        },
        {
          wrapper: ({ children }: { children: ReactNode }) =>
            createElement(QueryClientProvider, { client: queryClient }, children),
        },
      );

      if (trigger === "model event") {
        await emit({ event: "work_order_updated", payload: { factoryId: "factory-1", reason: "model_policy" } });
      } else {
        const onOpen = lastCall()[1].onOpen as () => void;
        act(() => {
          onOpen();
          onOpen();
        });
      }
      await waitFor(() => {
        for (const key of currentKeys) expect(queryClient.getQueryData(key)).toBe("updated");
      });
      for (const key of unrelatedKeys) expect(queryClient.getQueryData(key)).toBe("cached");
      await waitFor(() =>
        expect(queryClient.getQueryData(canvasKeys.detail("org-1", "factory-1-backlog"))).toMatchObject({
          component: "runnerCodex",
        }),
      );
      expect(queryClient.getQueryData(canvasKeys.detail("org-1", "other-factory-backlog"))).toMatchObject({
        component: "runnerSuperPlane",
      });
      unmount();
    },
  );
});

describe("useFactoryWebsocket stage run updates", () => {
  it.each(["factory-1", "other-factory"])("refreshes stage runs for updates from %s", async (factoryId) => {
    const queryClient = new QueryClient();
    const { unmount } = renderHook(() => useFactoryWebsocket("org-1", "factory-1"), {
      wrapper: ({ children }: { children: ReactNode }) =>
        createElement(QueryClientProvider, { client: queryClient }, children),
    });
    const stageKey = ["factory-stage-runs", "org-1", "factory-1", "summary"];
    const otherKey = ["factory-stage-runs", "org-1", "other-factory", "summary"];
    queryClient.setQueryData(stageKey, { stages: [] });
    queryClient.setQueryData(otherKey, { stages: [] });

    await emit({ event: "factory_stage_run_updated", payload: { factoryId, runId: "run-1" } });

    expect(queryClient.getQueryState(stageKey)?.isInvalidated).toBe(factoryId === "factory-1");
    expect(queryClient.getQueryState(otherKey)?.isInvalidated).toBe(false);
    unmount();
  });
});
