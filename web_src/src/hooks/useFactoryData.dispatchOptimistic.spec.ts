import { QueryClient, QueryClientProvider, type InfiniteData } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import type { FactoriesFactory, FactoriesWorkOrder } from "@/api-client";
import { buildLinePhaseBoard, collectLineBacklogOrders } from "@/pages/factories/lib/linePhaseRuns";
import type { WorkOrdersPage } from "@/pages/factories/lib/workOrderListPagination";

const { factoriesDispatchWorkOrder, factoriesResumeHandOffWorkOrder, factoriesListWorkOrders } = vi.hoisted(() => ({
  factoriesDispatchWorkOrder: vi.fn(),
  factoriesResumeHandOffWorkOrder: vi.fn(),
  factoriesListWorkOrders: vi.fn(),
}));

vi.mock("@/api-client", () => ({
  factoriesDispatchWorkOrder,
  factoriesResumeHandOffWorkOrder,
  factoriesListWorkOrders,
}));

import {
  factoryQueryKeys,
  useDispatchWorkOrder,
  useFactoryWorkOrders,
  useFactoryWorkOrdersPage,
} from "./useFactoryData";
import { applyWorkOrderToListCaches, removeWorkOrderFromListCaches } from "./workOrderListCache";

const ORGANIZATION_ID = "org-1";
const FACTORY_ID = "factory-1";

const LINE = { id: "line-1", name: "hotfix", steps: [{ app: { app: "app-build" } }] };

const FACTORY: FactoriesFactory = {
  id: FACTORY_ID,
  name: "Factory",
  lines: [LINE],
};

function draftOrder(): FactoriesWorkOrder {
  return { id: "wo-1", title: "Fix the outage", state: "STATE_DRAFT", lineDispatches: [] };
}

function createWrapper(queryClient: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return createElement(QueryClientProvider, { client: queryClient }, children);
  };
}

function seedClient(orders: FactoriesWorkOrder[]) {
  const queryClient = new QueryClient();
  queryClient.setQueryData(factoryQueryKeys.detail(ORGANIZATION_ID, FACTORY_ID), FACTORY);
  queryClient.setQueryData(factoryQueryKeys.workOrders(ORGANIZATION_ID, FACTORY_ID), orders);
  return queryClient;
}

function ordersInCache(queryClient: QueryClient): FactoriesWorkOrder[] {
  return queryClient.getQueryData<FactoriesWorkOrder[]>(factoryQueryKeys.workOrders(ORGANIZATION_ID, FACTORY_ID)) ?? [];
}

function seedPendingHandoff(source: "detail" | "list" | "page") {
  const order = {
    ...draftOrder(),
    pendingHandoff: { lineId: LINE.id, column: "verify", pullRequestUrl: "https://github.com/acme/app/pull/42" },
  };
  const queryClient = seedClient(source === "list" ? [order] : []);
  if (source === "detail") {
    queryClient.setQueryData(factoryQueryKeys.workOrderDetail(ORGANIZATION_ID, FACTORY_ID, "wo-1"), order);
  }
  const pageKey = factoryQueryKeys.workOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT", "STATE_OPEN"]);
  const page: InfiniteData<WorkOrdersPage> = {
    pages: [{ orders: source === "page" ? [order] : [draftOrder()], hasNextPage: false, totalCount: 1 }],
    pageParams: [undefined],
  };
  queryClient.setQueryData(pageKey, page);
  return { queryClient, order, pageKey, page };
}

describe("useDispatchWorkOrder optimistic cache patch", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    factoriesDispatchWorkOrder.mockReset();
    factoriesResumeHandOffWorkOrder.mockReset();
    factoriesListWorkOrders.mockReset();
  });

  it("moves the card to the first phase column before the dispatch request resolves", async () => {
    // A promise that never resolves during the assertions below stands in
    // for a dispatch request still in flight — the card must already be on
    // the board without any response, let alone a ListWorkOrders refetch.
    factoriesDispatchWorkOrder.mockReturnValue(new Promise(() => {}));

    const checkScores = [{ key: "quality", score: 4, maxScore: 5 }];
    const order = { ...draftOrder(), checkScores };
    const queryClient = seedClient([order]);
    const backlog = factoryQueryKeys.workOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT"]);
    queryClient.setQueryData(backlog, { pages: [{ orders: [order], hasNextPage: true }], pageParams: [undefined] });
    const open = factoryQueryKeys.workOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_OPEN"]);
    queryClient.setQueryData(open, { pages: [{ orders: [], hasNextPage: false }], pageParams: [undefined] });
    factoriesListWorkOrders.mockResolvedValue({ data: { orders: [order], hasNextPage: false } });
    const { result } = renderHook(
      () => ({
        dispatch: useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID),
        list: useFactoryWorkOrders(ORGANIZATION_ID, FACTORY_ID),
        backlog: useFactoryWorkOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT"], 1, { enabled: false }),
        open: useFactoryWorkOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_OPEN"], 1, { enabled: false }),
      }),
      { wrapper: createWrapper(queryClient) },
    );

    act(() => {
      result.current.dispatch.mutate({ orderId: "wo-1", lineName: "hotfix" });
    });

    // onMutate runs as a microtask, ahead of the (never-resolving) request
    // above; wait only for that patch, not for any response.
    await waitFor(() => {
      const orders = result.current.list.data ?? [];
      expect(collectLineBacklogOrders(orders).map((order) => order.id)).not.toContain("wo-1");
    });

    const orders = result.current.list.data ?? [];
    const board = buildLinePhaseBoard(LINE, orders);

    expect(board[0]?.runs.map((run) => run.workOrderId)).toContain("wo-1");
    expect(result.current.backlog.orders).toEqual([]);
    expect(result.current.backlog.hasNextPage).toBe(true);
    expect(queryClient.getQueryState(backlog)?.isInvalidated).toBe(false);
    expect(result.current.open.orders[0]?.checkScores).toEqual(checkScores);
    expect(factoriesDispatchWorkOrder).toHaveBeenCalledTimes(1);
    expect(factoriesResumeHandOffWorkOrder).not.toHaveBeenCalled();
  });

  it("rolls the card back to Backlog when the dispatch request fails", async () => {
    factoriesDispatchWorkOrder.mockRejectedValue(new Error("boom"));

    const original = [draftOrder()];
    const queryClient = seedClient(original);
    const { result } = renderHook(() => useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID), {
      wrapper: createWrapper(queryClient),
    });

    await act(async () => {
      await expect(result.current.mutateAsync({ orderId: "wo-1", lineName: "hotfix" })).rejects.toThrow("boom");
    });

    const orders = ordersInCache(queryClient);
    const board = buildLinePhaseBoard(LINE, orders);

    expect(board[0]?.runs.map((run) => run.workOrderId)).not.toContain("wo-1");
    expect(collectLineBacklogOrders(orders).map((order) => order.id)).toContain("wo-1");
    expect(orders).toEqual(original);
  });

  it("keeps a pending dispatch in its destination through board refreshes and rolls it back on failure", async () => {
    const order = draftOrder();
    const client = seedClient([order]);
    let fail!: (error: Error) => void;
    factoriesDispatchWorkOrder.mockReturnValue(
      new Promise((_resolve, reject) => {
        fail = reject;
      }),
    );
    factoriesListWorkOrders.mockImplementation(({ query }) =>
      Promise.resolve({
        data: {
          orders: query.states.includes("STATE_DRAFT") ? [order] : [],
          hasNextPage: false,
        },
      }),
    );
    const { result } = renderHook(
      () => ({
        dispatch: useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID),
        backlog: useFactoryWorkOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT"], 1),
        open: useFactoryWorkOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_OPEN"], 1),
      }),
      { wrapper: createWrapper(client) },
    );
    await waitFor(() => expect(result.current.backlog.orders).toEqual([order]));
    act(() => result.current.dispatch.mutate({ orderId: "wo-1", lineName: "hotfix" }));
    await waitFor(() => expect(factoriesDispatchWorkOrder).toHaveBeenCalled());
    const prefix = factoryQueryKeys.workOrdersPagePrefix(ORGANIZATION_ID, FACTORY_ID);
    await act(async () => {
      await client.invalidateQueries({ queryKey: prefix });
    });
    const backlogKey = factoryQueryKeys.workOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT"]);
    expect(queryOrders(client, backlogKey)).toEqual([order]);
    expect(result.current.backlog.orders).toEqual([]);
    expect(result.current.open.orders.map(({ id }) => id)).toEqual([order.id]);
    act(() => fail(new Error("dispatch failed")));
    await waitFor(() => expect(result.current.backlog.orders).toEqual([order]));
    expect(result.current.open.orders).toEqual([]);
  });

  it("keeps Load more and the repaired total while dispatch is pending, then leaves other cache changes intact on failure", async () => {
    const order = draftOrder();
    const archived = { ...draftOrder(), id: "archive" };
    const last = { ...draftOrder(), id: "last" };
    const client = seedClient([order, archived]);
    let rejectDispatch!: (error: Error) => void;
    factoriesDispatchWorkOrder.mockReturnValue(new Promise((_resolve, reject) => (rejectDispatch = reject)));
    let finishTail!: (response: unknown) => void;
    factoriesListWorkOrders
      .mockResolvedValueOnce({ data: { orders: [order], hasNextPage: true, totalCount: 3 } })
      .mockImplementationOnce(() => new Promise((resolve) => (finishTail = resolve)))
      .mockResolvedValueOnce({ data: { orders: [order], hasNextPage: true, totalCount: 2 } });
    const { result } = renderHook(
      () => ({
        dispatch: useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID),
        backlog: useFactoryWorkOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT"], 2),
      }),
      { wrapper: createWrapper(client) },
    );
    await waitFor(() => expect(result.current.backlog.orders).toEqual([order]));
    act(() => result.current.dispatch.mutate({ orderId: order.id!, lineName: LINE.name }));
    await waitFor(() => expect(result.current.backlog.orders).toEqual([]));
    expect(result.current.backlog.hasNextPage).toBe(true);
    expect(result.current.backlog.totalCount).toBe(2);
    await act(async () => {
      const loading = result.current.backlog.fetchNextPage();
      removeWorkOrderFromListCaches(client, ORGANIZATION_ID, FACTORY_ID, archived.id!);
      finishTail({ data: { orders: [last], hasNextPage: false, totalCount: 3 } });
      await loading;
    });
    await waitFor(() => expect(result.current.backlog.orders).toEqual([last]));
    expect(result.current.backlog.totalCount).toBe(1);
    expect(factoriesListWorkOrders.mock.calls[1]?.[0].query.beforeId).toBe(order.id);
    const key = factoryQueryKeys.workOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT"]);
    await act(async () => {
      rejectDispatch(new Error("dispatch failed"));
    });
    await waitFor(() => expect(result.current.backlog.orders).toEqual([order, last]));
    expect(queryOrders(client, key)).toEqual([order, last]);
    expect(ordersInCache(client)).toEqual([order]);
  });

  it("uses a newer assignee and keeps an equal-timestamp server dispatch from Load more", async () => {
    const order = { ...draftOrder(), assignees: [{ id: "alice" }], updatedAt: "2026-01-01T00:00:00Z" };
    const updated = { ...order, assignees: [{ id: "bob" }], updatedAt: "2026-01-02T00:00:00Z" };
    const confirmed: FactoriesWorkOrder = {
      ...updated,
      state: "STATE_OPEN",
      lineDispatches: [{ id: "server-dispatch", line: { id: LINE.id }, stepExecutions: [{ id: "server-run" }] }],
    };
    const other = { id: "other", state: "STATE_OPEN" };
    factoriesDispatchWorkOrder.mockReturnValue(new Promise(() => {}));
    factoriesListWorkOrders.mockImplementation(({ query }) =>
      Promise.resolve(
        query.states.includes("STATE_DRAFT")
          ? { data: { orders: [order], hasNextPage: false, totalCount: 1 } }
          : { data: { orders: [other], hasNextPage: true } },
      ),
    );
    const client = seedClient([order]);
    const { result, rerender } = renderHook(
      ({ enabled }) => ({
        dispatch: useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID),
        open: useFactoryWorkOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_OPEN"], 1, { enabled }),
        backlog: useFactoryWorkOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT"], 2),
      }),
      { initialProps: { enabled: false }, wrapper: createWrapper(client) },
    );
    await waitFor(() => expect(result.current.backlog.orders).toEqual([order]));
    act(() => result.current.dispatch.mutate({ orderId: order.id!, lineName: LINE.name }));
    await waitFor(() => expect(result.current.open.orders[0]?.assignees).toEqual(order.assignees));
    act(() => applyWorkOrderToListCaches(client, ORGANIZATION_ID, FACTORY_ID, order.id!, updated));
    rerender({ enabled: true });
    await waitFor(() => expect(result.current.open.orders.map(({ id }) => id)).toEqual([order.id, other.id]));
    expect(result.current.open.orders[0]?.assignees).toEqual(updated.assignees);
    factoriesListWorkOrders.mockResolvedValueOnce({ data: { orders: [confirmed], hasNextPage: false } });
    await act(async () => {
      await result.current.open.fetchNextPage();
    });
    const key = factoryQueryKeys.workOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_OPEN"]);
    expect(queryOrders(client, key)).toEqual([other, confirmed]);
    await waitFor(() => expect(result.current.open.orders).toEqual([other, confirmed]));
    expect(result.current.backlog.orders).toEqual([]);
    expect(result.current.backlog.totalCount).toBe(0);
  });

  it.each([true, false])("keeps the Backlog total through dispatch success with loaded source=%s", async (loaded) => {
    const order = draftOrder();
    const remaining = { ...order, id: "remaining" };
    const confirmed = { ...order, state: "STATE_OPEN", lineDispatches: [{ id: "dispatch", line: { id: LINE.id } }] };
    const client = seedClient([order]);
    let finishDispatch!: (response: unknown) => void;
    factoriesDispatchWorkOrder.mockImplementation(() => new Promise((resolve) => (finishDispatch = resolve)));
    factoriesListWorkOrders
      .mockResolvedValueOnce({ data: { orders: [loaded ? order : remaining], hasNextPage: true, totalCount: 4 } })
      .mockImplementation(() => new Promise(() => {}));
    const { result } = renderHook(
      () => ({
        dispatch: useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID),
        backlog: useFactoryWorkOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT"], 1),
      }),
      { wrapper: createWrapper(client) },
    );
    await waitFor(() => expect(result.current.backlog.totalCount).toBe(4));
    act(() => result.current.dispatch.mutate({ orderId: order.id!, lineName: LINE.name }));
    await waitFor(() => expect(result.current.backlog.totalCount).toBe(3));
    act(() => finishDispatch({ data: { order: confirmed } }));
    await waitFor(() => expect(result.current.dispatch.isSuccess).toBe(true));
    expect(result.current.backlog.totalCount).toBe(3);
  });

  it("does not subtract a retained Backlog row from a newer page count that may already exclude it", async () => {
    const order = draftOrder();
    const remaining = { ...order, id: "remaining" };
    const client = seedClient([order]);
    let finishDispatch!: (response: unknown) => void;
    factoriesDispatchWorkOrder.mockImplementation(() => new Promise((resolve) => (finishDispatch = resolve)));
    factoriesListWorkOrders
      .mockResolvedValueOnce({ data: { orders: [order], hasNextPage: true, totalCount: 4 } })
      .mockResolvedValueOnce({ data: { orders: [remaining], hasNextPage: false, totalCount: 3 } })
      .mockImplementation(() => new Promise(() => {}));
    const { result } = renderHook(
      () => ({
        dispatch: useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID),
        backlog: useFactoryWorkOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT"], 1),
      }),
      { wrapper: createWrapper(client) },
    );
    await waitFor(() => expect(result.current.backlog.totalCount).toBe(4));
    act(() => result.current.dispatch.mutate({ orderId: order.id!, lineName: LINE.name }));
    await waitFor(() => expect(result.current.backlog.totalCount).toBe(3));
    await act(async () => {
      await result.current.backlog.fetchNextPage();
    });
    await waitFor(() => expect(result.current.backlog.orders).toEqual([remaining]));
    expect(result.current.backlog.totalCount).toBeNull();
    act(() => finishDispatch({ data: { order: { ...order, state: "STATE_OPEN" } } }));
    await waitFor(() => expect(result.current.dispatch.isSuccess).toBe(true));
    expect(result.current.backlog.totalCount).toBeNull();
  });

  it.each([false, true])(
    "only reports a fresh total when an absent dispatch source is known with more pages=%s",
    async (hasNextPage) => {
      const order = draftOrder();
      const remaining = { ...draftOrder(), id: "remaining" };
      const client = seedClient([order]);
      factoriesDispatchWorkOrder.mockReturnValue(new Promise(() => {}));
      const initialTotal = hasNextPage ? 4 : 2;
      factoriesListWorkOrders
        .mockResolvedValueOnce({ data: { orders: [order, remaining], hasNextPage, totalCount: initialTotal } })
        .mockResolvedValueOnce({ data: { orders: [remaining], hasNextPage, totalCount: initialTotal - 1 } });
      const { result } = renderHook(
        () => ({
          dispatch: useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID),
          backlog: useFactoryWorkOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT"], 2),
        }),
        { wrapper: createWrapper(client) },
      );
      await waitFor(() => expect(result.current.backlog.totalCount).toBe(initialTotal));
      act(() => result.current.dispatch.mutate({ orderId: order.id!, lineName: LINE.name }));
      await waitFor(() => expect(result.current.backlog.orders).toEqual([remaining]));
      await act(async () => {
        await client.invalidateQueries({
          queryKey: factoryQueryKeys.workOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT"]),
        });
      });
      expect(
        queryOrders(client, factoryQueryKeys.workOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_DRAFT"])),
      ).toEqual([remaining]);
      await waitFor(() => expect(result.current.backlog.totalCount).toBe(hasNextPage ? null : initialTotal - 1));
    },
  );

  it("keeps the partial Done total when the live cache removes a reopened task", async () => {
    const order = draftOrder();
    const client = seedClient([order]);
    const now = Date.now();
    const confirmed: FactoriesWorkOrder = {
      ...order,
      state: "STATE_OPEN",
      updatedAt: new Date(now - 2000).toISOString(),
      lineDispatches: [{ id: "dispatched", line: { id: LINE.id } }],
    };
    const done = { ...confirmed, state: "STATE_CLOSED" as const, updatedAt: new Date(now - 1000).toISOString() };
    const reopened = { ...confirmed, updatedAt: new Date(now).toISOString() };
    const other = { id: "other", state: "STATE_CLOSED" as const };
    factoriesDispatchWorkOrder.mockReturnValue(new Promise(() => {}));
    factoriesListWorkOrders
      .mockResolvedValueOnce({ data: { orders: [other], hasNextPage: true, totalCount: 4 } })
      .mockResolvedValueOnce({ data: { orders: [done, other], hasNextPage: true, totalCount: 5 } });
    const { result, rerender } = renderHook(
      ({ enabled }) => ({
        dispatch: useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID),
        done: useFactoryWorkOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_CLOSED"], 2, { enabled }),
      }),
      { initialProps: { enabled: false }, wrapper: createWrapper(client) },
    );
    act(() => result.current.dispatch.mutate({ orderId: order.id!, lineName: LINE.name }));
    await waitFor(() => expect(factoriesDispatchWorkOrder).toHaveBeenCalledTimes(1));
    act(() => applyWorkOrderToListCaches(client, ORGANIZATION_ID, FACTORY_ID, order.id!, confirmed));
    rerender({ enabled: true });
    await waitFor(() => expect(result.current.done.totalCount).toBe(4));
    act(() => applyWorkOrderToListCaches(client, ORGANIZATION_ID, FACTORY_ID, order.id!, done));
    await waitFor(() => expect(result.current.done.orders.map(({ id }) => id)).toEqual([order.id, other.id]));
    await act(async () => {
      await client.invalidateQueries({
        queryKey: factoryQueryKeys.workOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_CLOSED"]),
      });
    });
    await waitFor(() => expect(result.current.done.totalCount).toBe(5));
    act(() => applyWorkOrderToListCaches(client, ORGANIZATION_ID, FACTORY_ID, order.id!, reopened));
    await waitFor(() => expect(result.current.done.orders).toEqual([other]));
    expect(result.current.done.totalCount).toBe(4);
    expect(factoriesListWorkOrders).toHaveBeenCalledTimes(2);
  });

  it("does not clear another pending dispatch when an archived dispatch fails", async () => {
    const orders = ["a", "b", "c"].map((id) => ({ ...draftOrder(), id }));
    const client = seedClient(orders);
    const reject = new Map<string, (error: Error) => void>();
    factoriesDispatchWorkOrder.mockImplementation(
      ({ path }) => new Promise((_resolve, fail) => reject.set(path.orderId, fail)),
    );
    factoriesListWorkOrders.mockResolvedValue({ data: { orders: [], hasNextPage: false } });
    const { result } = renderHook(
      () => ({
        dispatch: useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID),
        open: useFactoryWorkOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_OPEN"], 2),
      }),
      { wrapper: createWrapper(client) },
    );
    const start = (orderId: string) => act(() => result.current.dispatch.mutate({ orderId, lineName: LINE.name }));
    const fail = (orderId: string) => act(() => reject.get(orderId)?.(new Error("dispatch failed")));
    start("a");
    start("b");
    const visibleIds = () => result.current.open.orders.map(({ id }) => id);
    await waitFor(() => expect(visibleIds()).toEqual(["b", "a"]));
    act(() => removeWorkOrderFromListCaches(client, ORGANIZATION_ID, FACTORY_ID, "a"));
    fail("b");
    await waitFor(() => expect(visibleIds()).toEqual([]));
    start("c");
    await waitFor(() => expect(visibleIds()).toEqual(["c"]));
    fail("a");
    await act(async () => {
      await client.invalidateQueries({
        queryKey: factoryQueryKeys.workOrdersPage(ORGANIZATION_ID, FACTORY_ID, ["STATE_OPEN"]),
      });
    });
    expect(visibleIds()).toEqual(["c"]);
    expect(ordersInCache(client).map(({ id }) => id)).toEqual(["b", "c"]);
  });

  it("writes the server order into the cache once the dispatch resolves", async () => {
    const serverOrder: FactoriesWorkOrder = {
      id: "wo-1",
      title: "Fix the outage",
      state: "STATE_OPEN",
      lineDispatches: [
        {
          id: "dispatch-real-1",
          line: { id: LINE.id, name: LINE.name },
          state: "STATE_ACTIVE",
          createdAt: "2026-08-31T00:00:00.000Z",
          stepExecutions: [
            {
              id: "execution-real-1",
              stepIndex: 0,
              state: "STATE_PENDING",
              createdAt: "2026-08-31T00:00:00.000Z",
              updatedAt: "2026-08-31T00:00:00.000Z",
              run: { id: "run-real-1", appId: "app-build" },
            },
          ],
        },
      ],
    };
    factoriesDispatchWorkOrder.mockResolvedValue({ data: { order: serverOrder } });

    const queryClient = seedClient([draftOrder()]);
    const { result } = renderHook(() => useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID), {
      wrapper: createWrapper(queryClient),
    });

    await act(async () => {
      await result.current.mutateAsync({ orderId: "wo-1", lineName: "hotfix" });
    });

    const orders = ordersInCache(queryClient);
    expect(orders.find((order) => order.id === "wo-1")).toMatchObject(serverOrder);

    const board = buildLinePhaseBoard(LINE, orders);
    expect(board[0]?.runs.map((run) => run.workOrderId)).toContain("wo-1");
  });

  it("falls back to invalidate-only when the line isn't in the factory-detail cache yet", async () => {
    factoriesDispatchWorkOrder.mockReturnValue(new Promise(() => {}));

    const queryClient = new QueryClient();
    queryClient.setQueryData(factoryQueryKeys.workOrders(ORGANIZATION_ID, FACTORY_ID), [draftOrder()]);
    const { result } = renderHook(() => useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID), {
      wrapper: createWrapper(queryClient),
    });

    act(() => {
      result.current.mutate({ orderId: "wo-1", lineName: "hotfix" });
    });

    const orders = ordersInCache(queryClient);
    expect(orders).toEqual([draftOrder()]);
  });

  it.each(["detail", "list", "page"] as const)("resumes a pending handoff from the %s cache", async (source) => {
    const { queryClient, pageKey } = seedPendingHandoff(source);
    const serverOrder: FactoriesWorkOrder = {
      ...draftOrder(),
      state: "STATE_OPEN",
      lineDispatches: [{ id: "resumed-dispatch", line: { id: LINE.id, name: LINE.name }, state: "STATE_ACTIVE" }],
    };
    factoriesDispatchWorkOrder.mockResolvedValue({ data: { order: serverOrder } });
    factoriesResumeHandOffWorkOrder.mockResolvedValue({ data: { order: serverOrder } });
    const { result } = renderHook(() => useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID), {
      wrapper: createWrapper(queryClient),
    });

    await act(async () => {
      await result.current.mutateAsync({
        orderId: "wo-1",
        lineName: "hotfix",
        model: "codex/model-1",
        thinkingLevel: "high",
      });
    });

    expect(factoriesDispatchWorkOrder).not.toHaveBeenCalled();
    expect(factoriesResumeHandOffWorkOrder).toHaveBeenCalledTimes(1);
    expect(factoriesResumeHandOffWorkOrder).toHaveBeenCalledWith(
      expect.objectContaining({
        path: { factoryId: FACTORY_ID, orderId: "wo-1" },
        body: { model: "codex/model-1", thinkingLevel: "high" },
      }),
    );
    const detail = queryClient.getQueryData<FactoriesWorkOrder>(
      factoryQueryKeys.workOrderDetail(ORGANIZATION_ID, FACTORY_ID, "wo-1"),
    );
    const pageOrder = queryClient.getQueryData<InfiniteData<WorkOrdersPage>>(pageKey)?.pages[0]?.orders[0];
    expect(detail).toEqual(serverOrder);
    for (const cachedOrder of [pageOrder, ordersInCache(queryClient)[0]]) {
      expect(cachedOrder).toMatchObject(serverOrder);
      expect(cachedOrder?.pendingHandoff).toBeUndefined();
    }
  });

  it.each(["detail", "list", "page"] as const)(
    "restores caches and keeps the pending handoff from %s after resume fails",
    async (source) => {
      const { queryClient, order, pageKey, page } = seedPendingHandoff(source);
      const previousOrders = ordersInCache(queryClient);
      factoriesDispatchWorkOrder.mockRejectedValue(new Error("ordinary dispatch used"));
      factoriesResumeHandOffWorkOrder.mockRejectedValue(new Error("connection unavailable"));
      const { result } = renderHook(() => useDispatchWorkOrder(ORGANIZATION_ID, FACTORY_ID), {
        wrapper: createWrapper(queryClient),
      });

      await act(async () => {
        await expect(result.current.mutateAsync({ orderId: "wo-1", lineName: "hotfix" })).rejects.toThrow(
          "connection unavailable",
        );
      });

      expect(factoriesDispatchWorkOrder).not.toHaveBeenCalled();
      expect(ordersInCache(queryClient)).toEqual(previousOrders);
      expect(queryClient.getQueryData(pageKey)).toEqual(page);
      const pendingOrder =
        source === "detail"
          ? queryClient.getQueryData<FactoriesWorkOrder>(
              factoryQueryKeys.workOrderDetail(ORGANIZATION_ID, FACTORY_ID, "wo-1"),
            )
          : source === "list"
            ? ordersInCache(queryClient)[0]
            : queryClient.getQueryData<InfiniteData<WorkOrdersPage>>(pageKey)?.pages[0]?.orders[0];
      expect(pendingOrder?.pendingHandoff).toEqual(order.pendingHandoff);
    },
  );
});

function queryOrders(client: QueryClient, key: readonly unknown[]) {
  return client.getQueryData<InfiniteData<WorkOrdersPage>>(key)?.pages.flatMap((page) => page.orders);
}
