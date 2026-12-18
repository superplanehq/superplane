import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { BOARD_BACKLOG_PAGE_SIZE, BOARD_BACKLOG_STATES } from "@/pages/factories/lib/workOrderListPagination";

const { factoriesCloseWorkOrder, factoriesListWorkOrders } = vi.hoisted(() => ({
  factoriesCloseWorkOrder: vi.fn(),
  factoriesListWorkOrders: vi.fn(),
}));

vi.mock("@/api-client", () => ({
  factoriesCloseWorkOrder,
  factoriesListWorkOrders,
}));

import { factoryQueryKeys, useCloseWorkOrder, useFactoryWorkOrders, useFactoryWorkOrdersPage } from "./useFactoryData";
import { applyWorkOrderToListCaches, removeWorkOrderFromListCaches } from "./workOrderListCache";

function createWrapper(queryClient: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return createElement(QueryClientProvider, { client: queryClient }, children);
  };
}

function ordersPage(orders: { id: string }[]) {
  return { data: { orders, hasNextPage: false } };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((resolvePromise) => {
    resolve = resolvePromise;
  });
  return { promise, resolve };
}

describe("useFactoryWorkOrdersPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("loads historical task identities without putting archived tasks in the active list cache", async () => {
    const archived = { id: "archived", key: "SP-42", title: "Past task" };
    factoriesListWorkOrders.mockImplementation(({ query }: { query: { includeArchived?: boolean } }) =>
      Promise.resolve(ordersPage(query.includeArchived ? [archived] : [])),
    );
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { result } = renderHook(
      () => ({
        active: useFactoryWorkOrders("org-1", "factory-1"),
        history: useFactoryWorkOrders("org-1", "factory-1", { includeArchived: true }),
      }),
      { wrapper: createWrapper(queryClient) },
    );
    await waitFor(() => expect(result.current.history.data).toEqual([archived]));
    expect(result.current.active.data).toEqual([]);
  });

  /**
   * Scope and owner are part of the query key, so a filter change starts a new
   * query. Without the previous pages to hold, the board has no data to render
   * and drops into its full-screen loading state.
   */
  it("keeps the previous pages while the next board filter loads", async () => {
    let resolveNextPage: ((page: unknown) => void) | undefined;
    factoriesListWorkOrders.mockResolvedValueOnce(ordersPage([{ id: "wo-1" }])).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveNextPage = resolve;
        }),
    );

    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { result, rerender } = renderHook(
      ({ userId }: { userId?: string }) =>
        useFactoryWorkOrdersPage("org-1", "factory-1", BOARD_BACKLOG_STATES, BOARD_BACKLOG_PAGE_SIZE, { userId }),
      { initialProps: { userId: undefined as string | undefined }, wrapper: createWrapper(queryClient) },
    );

    await waitFor(() => expect(result.current.orders).toEqual([{ id: "wo-1" }]));

    rerender({ userId: "user-1" });

    await waitFor(() => expect(result.current.isPlaceholderData).toBe(true));
    expect(result.current.isLoading).toBe(false);
    expect(result.current.orders).toEqual([{ id: "wo-1" }]);

    resolveNextPage?.(ordersPage([{ id: "wo-2" }]));

    await waitFor(() => expect(result.current.orders).toEqual([{ id: "wo-2" }]));
    expect(result.current.isPlaceholderData).toBe(false);
  });

  it("sends close results on the list query", async () => {
    factoriesListWorkOrders.mockResolvedValueOnce(ordersPage([{ id: "wo-failed" }]));
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { result } = renderHook(
      () =>
        useFactoryWorkOrdersPage("org-1", "factory-1", ["STATE_CLOSED"], BOARD_BACKLOG_PAGE_SIZE, {
          results: ["RESULT_FAILED"],
        }),
      { wrapper: createWrapper(queryClient) },
    );

    await waitFor(() => expect(result.current.orders).toEqual([{ id: "wo-failed" }]));
    expect(factoriesListWorkOrders).toHaveBeenCalledWith(
      expect.objectContaining({
        query: expect.objectContaining({
          states: ["STATE_CLOSED"],
          results: ["RESULT_FAILED"],
        }),
      }),
    );
  });

  it("sends the line on the list query", async () => {
    factoriesListWorkOrders.mockResolvedValueOnce(ordersPage([{ id: "wo-failed" }]));
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { result } = renderHook(
      () =>
        useFactoryWorkOrdersPage("org-1", "factory-1", ["STATE_CLOSED"], BOARD_BACKLOG_PAGE_SIZE, {
          results: ["RESULT_FAILED"],
          lineId: "line-1",
        }),
      { wrapper: createWrapper(queryClient) },
    );

    await waitFor(() => expect(result.current.orders).toEqual([{ id: "wo-failed" }]));
    expect(factoriesListWorkOrders).toHaveBeenCalledWith(
      expect.objectContaining({
        query: expect.objectContaining({
          lineId: "line-1",
          results: ["RESULT_FAILED"],
        }),
      }),
    );
  });
});

describe("useCloseWorkOrder archive pagination", () => {
  const order = { id: "archived", state: "STATE_DRAFT", assignees: [{ id: "user-1" }] };
  const organizationId = "org-1";
  const factoryId = "factory-1";

  function archiveScenario(detailAddress = order.id) {
    factoriesListWorkOrders.mockReset();
    factoriesCloseWorkOrder.mockReset();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(factoryQueryKeys.workOrderDetail(organizationId, factoryId, detailAddress), order);
    const response = deferred<{ data: { order: object } }>();
    factoriesCloseWorkOrder.mockReturnValueOnce(response.promise);
    return {
      client,
      wrapper: createWrapper(client),
      finish: () =>
        response.resolve({ data: { order: { ...order, state: "STATE_CLOSED", result: "RESULT_ARCHIVED" } } }),
    };
  }

  it.each([order.id, "42"])("updates an unloaded task's total with detail cached as %s", async (address) => {
    const { wrapper, finish } = archiveScenario(address);
    const firstPage = { orders: [{ id: "other" }], hasNextPage: true };
    factoriesListWorkOrders
      .mockResolvedValueOnce({ data: { ...firstPage, totalCount: 3 } })
      .mockResolvedValueOnce({ data: { ...firstPage, totalCount: 2 } });

    const { result, rerender } = renderHook(
      ({ enabled }) => ({
        page: useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_BACKLOG_STATES, 1, {
          enabled,
          userId: "user-1",
        }),
        close: useCloseWorkOrder(organizationId, factoryId),
      }),
      { wrapper, initialProps: { enabled: false } },
    );
    act(() => result.current.close.mutate({ orderId: order.id, result: "RESULT_ARCHIVED" }));
    await waitFor(() => expect(factoriesCloseWorkOrder).toHaveBeenCalledTimes(1));
    rerender({ enabled: true });
    await waitFor(() => expect(result.current.page.totalCount).toBe(3));
    act(finish);

    await waitFor(() => expect(result.current.page.totalCount).toBe(2));
  });

  it("refreshes an in-flight first page even if its assignee does not match the cached task", async () => {
    const { wrapper, finish } = archiveScenario();
    const stalePage = deferred<ReturnType<typeof ordersPage>>();
    factoriesListWorkOrders.mockReturnValueOnce(stalePage.promise).mockResolvedValueOnce(ordersPage([{ id: "other" }]));
    const { result } = renderHook(
      () => ({
        page: useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_BACKLOG_STATES, 1, { userId: "user-2" }),
        close: useCloseWorkOrder(organizationId, factoryId),
      }),
      { wrapper },
    );
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(1));
    await act(async () => {
      const archived = result.current.close.mutateAsync({ orderId: order.id, result: "RESULT_ARCHIVED" });
      finish();
      await archived;
      stalePage.resolve(ordersPage([{ id: order.id }]));
    });

    await waitFor(() => expect(result.current.page.orders).toEqual([{ id: "other" }]));
  });

  it("resumes Load more after a reconnect replaces the cursor refresh", async () => {
    const { client, wrapper, finish } = archiveScenario();
    const staleLoad = deferred<ReturnType<typeof ordersPage>>();
    const firstRefresh = deferred<ReturnType<typeof ordersPage>>();
    factoriesListWorkOrders
      .mockResolvedValueOnce({ data: { orders: [order], hasNextPage: true } })
      .mockReturnValueOnce(staleLoad.promise)
      .mockReturnValueOnce(firstRefresh.promise)
      .mockResolvedValueOnce({ data: { orders: [{ id: "fresh-cursor" }], hasNextPage: true } })
      .mockResolvedValueOnce(ordersPage([{ id: "next-task" }]));
    const { result } = renderHook(
      () => ({
        page: useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_BACKLOG_STATES, 1),
        close: useCloseWorkOrder(organizationId, factoryId),
      }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.page.hasNextPage).toBe(true));
    await act(async () => {
      void result.current.page.fetchNextPage();
      const archived = result.current.close.mutateAsync({ orderId: order.id, result: "RESULT_ARCHIVED" });
      finish();
      await archived;
    });
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(3));
    await act(async () => {
      await client.invalidateQueries({ queryKey: factoryQueryKeys.workOrdersPagePrefix(organizationId, factoryId) });
      firstRefresh.resolve(ordersPage([{ id: "stale-task" }]));
      staleLoad.resolve(ordersPage([{ id: "stale-task" }]));
    });

    await waitFor(() => expect(result.current.page.orders).toEqual([{ id: "fresh-cursor" }, { id: "next-task" }]));
  });

  it("resumes from the last valid cached cursor if a replacement refresh fails", async () => {
    const { client, wrapper, finish } = archiveScenario();
    const staleLoad = deferred<ReturnType<typeof ordersPage>>();
    factoriesListWorkOrders
      .mockResolvedValueOnce({ data: { orders: [{ id: "valid-cursor" }, order], hasNextPage: true } })
      .mockReturnValueOnce(staleLoad.promise)
      .mockRejectedValueOnce(new Error("Refresh failed"))
      .mockResolvedValueOnce(ordersPage([{ id: "next-task" }]));
    const { result } = renderHook(
      () => ({
        page: useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_BACKLOG_STATES, 2),
        close: useCloseWorkOrder(organizationId, factoryId),
      }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.page.hasNextPage).toBe(true));
    await act(async () => {
      void result.current.page.fetchNextPage();
      // Simulate the reconnect arriving as the archive patches the board.
      const unsubscribe = client.getQueryCache().subscribe((event) => {
        if (
          event.type === "updated" &&
          event.action.type === "success" &&
          event.action.manual &&
          event.query.queryKey[3] === "work-orders-page"
        ) {
          unsubscribe();
          void client.invalidateQueries({ queryKey: factoryQueryKeys.workOrdersPagePrefix(organizationId, factoryId) });
        }
      });
      const archived = result.current.close.mutateAsync({ orderId: order.id, result: "RESULT_ARCHIVED" });
      finish();
      await archived;
    });

    await waitFor(() => expect(result.current.page.orders).toEqual([{ id: "valid-cursor" }, { id: "next-task" }]));
    expect(factoriesListWorkOrders.mock.calls.map(([input]) => input.query.beforeId)).toEqual([
      undefined,
      order.id,
      undefined,
      "valid-cursor",
    ]);
  });

  it("keeps an archive and its new total when switching filters during a refetch", async () => {
    const { client, wrapper, finish } = archiveScenario();
    const other = { id: "other", title: "Other task" };
    const stale = { data: { orders: [order, other], hasNextPage: false, totalCount: 2 } };
    const refetch = deferred<typeof stale>();
    factoriesListWorkOrders
      .mockResolvedValueOnce(stale)
      .mockReturnValueOnce(refetch.promise)
      .mockResolvedValueOnce(ordersPage([{ id: "filtered" }]))
      .mockResolvedValueOnce({ data: { orders: [other], hasNextPage: false, totalCount: 1 } });
    const { result, rerender } = renderHook(
      ({ userId }: { userId?: string }) => ({
        page: useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_BACKLOG_STATES, 2, { userId }),
        close: useCloseWorkOrder(organizationId, factoryId),
      }),
      { wrapper, initialProps: { userId: undefined } as { userId?: string } },
    );
    await waitFor(() => expect(result.current.page.totalCount).toBe(2));
    act(() => {
      void client.invalidateQueries({ queryKey: factoryQueryKeys.workOrdersPagePrefix(organizationId, factoryId) });
    });
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(2));
    await act(async () => {
      const archived = result.current.close.mutateAsync({ orderId: order.id, result: "RESULT_ARCHIVED" });
      finish();
      await archived;
    });
    rerender({ userId: "user-2" });
    await waitFor(() => expect(result.current.page.orders).toEqual([{ id: "filtered" }]));
    expect(factoriesListWorkOrders.mock.calls[1]?.[0].signal.aborted).toBe(true);
    expect(
      client.getQueryData(factoryQueryKeys.workOrdersPage(organizationId, factoryId, BOARD_BACKLOG_STATES)),
    ).toMatchObject({
      pageParams: [undefined],
      pages: [{ orders: [other], hasNextPage: false, totalCount: 1 }],
    });
    rerender({ userId: undefined });
    expect(result.current.page.orders).toEqual([other]);
    expect(result.current.page.totalCount).toBe(1);
    await act(async () => {
      refetch.resolve(stale);
    });
    await waitFor(() => expect(result.current.page.orders).toEqual([other]));
    expect(result.current.page.totalCount).toBe(1);
  });

  it("reconciles a stale refetch after the websocket removal path drops an unloaded task", async () => {
    const { client, wrapper } = archiveScenario();
    const current = { data: { orders: [{ id: "other" }], hasNextPage: false, totalCount: 1 } };
    const stale = deferred<typeof current>();
    factoriesListWorkOrders
      .mockResolvedValueOnce(current)
      .mockReturnValueOnce(stale.promise)
      .mockResolvedValueOnce(current);
    const { result } = renderHook(() => useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_BACKLOG_STATES, 2), {
      wrapper,
    });
    await waitFor(() => expect(result.current.totalCount).toBe(1));
    const refresh = client.invalidateQueries({
      queryKey: factoryQueryKeys.workOrdersPagePrefix(organizationId, factoryId),
    });
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(2));
    await act(async () => {
      removeWorkOrderFromListCaches(client, organizationId, factoryId, order.id);
      stale.resolve({ data: { ...current.data, orders: [...current.data.orders, order], totalCount: 2 } });
      await refresh;
    });

    expect(result.current.orders).toEqual(current.data.orders);
    expect(result.current.totalCount).toBe(1);
  });

  it("keeps websocket edits without subtracting a moved card from the repaired total twice", async () => {
    const { client, wrapper, finish } = archiveScenario();
    const staleTail = deferred<{ data: { orders: { id: string }[]; hasNextPage: boolean; totalCount: number } }>();
    const first = { data: { orders: [{ id: "moved" }, { id: "first" }], hasNextPage: true, totalCount: 4 } };
    const second = { data: { orders: [{ id: "second" }], hasNextPage: true, totalCount: 4 } };
    const repair = deferred<typeof second>();
    factoriesListWorkOrders
      .mockResolvedValueOnce(first)
      .mockResolvedValueOnce(second)
      .mockResolvedValueOnce(first)
      .mockReturnValueOnce(staleTail.promise)
      .mockReturnValueOnce(repair.promise)
      .mockResolvedValueOnce({ data: { orders: [{ id: "first" }], hasNextPage: true, totalCount: 2 } });
    const { result } = renderHook(
      () => ({
        page: useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_BACKLOG_STATES, 2),
        close: useCloseWorkOrder(organizationId, factoryId),
      }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.page.hasNextPage).toBe(true));
    await act(async () => {
      await result.current.page.fetchNextPage();
    });
    act(() => {
      void client.invalidateQueries({ queryKey: factoryQueryKeys.workOrdersPagePrefix(organizationId, factoryId) });
    });
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(4));
    await act(async () => {
      const archived = result.current.close.mutateAsync({ orderId: order.id, result: "RESULT_ARCHIVED" });
      finish();
      await archived;
      staleTail.resolve({ data: { orders: [order], hasNextPage: true, totalCount: 4 } });
    });
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(5));
    await act(async () => {
      applyWorkOrderToListCaches(client, organizationId, factoryId, "first", {
        id: "first",
        state: "STATE_DRAFT",
        title: "Title from websocket",
      });
      applyWorkOrderToListCaches(client, organizationId, factoryId, "moved", { id: "moved", state: "STATE_OPEN" });
      repair.resolve({ data: { ...second.data, hasNextPage: false, totalCount: 3 } });
    });

    await waitFor(() =>
      expect(result.current.page.orders).toEqual([
        expect.objectContaining({ id: "first", title: "Title from websocket" }),
        { id: "second" },
      ]),
    );
    expect(result.current.page.totalCount).toBe(2);
    expect(factoriesListWorkOrders.mock.calls.map(([input]) => input.query.beforeId)).toEqual([
      undefined,
      "first",
      undefined,
      "first",
      "first",
      undefined,
    ]);
    expect(factoriesListWorkOrders.mock.calls[5]?.[0].query.limit).toBe(1);
  });

  it("preserves a websocket patch without recounting an unrelated column", async () => {
    const { client, wrapper, finish } = archiveScenario();
    const unrelatedPage = deferred<{ data: { orders: { id: string }[]; hasNextPage: boolean; totalCount: number } }>();
    const stalePage = deferred<ReturnType<typeof ordersPage>>();
    let archived = false;
    factoriesListWorkOrders.mockImplementation(({ query }: { query: { states: string[]; beforeId?: string } }) => {
      if (query.states.includes("STATE_OPEN")) {
        return query.beforeId
          ? unrelatedPage.promise
          : Promise.resolve({ data: { orders: [{ id: "open-1" }], hasNextPage: true, totalCount: 2 } });
      }
      if (query.beforeId === order.id) return stalePage.promise;
      if (query.beforeId === "draft-2") return Promise.resolve(ordersPage([{ id: "draft-3" }]));
      return Promise.resolve({ data: { orders: [archived ? { id: "draft-2" } : order], hasNextPage: true } });
    });

    const { result } = renderHook(
      () => ({
        affected: useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_BACKLOG_STATES, 1),
        unrelated: useFactoryWorkOrdersPage(organizationId, factoryId, ["STATE_OPEN"], 2),
        close: useCloseWorkOrder(organizationId, factoryId),
      }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.affected.hasNextPage && result.current.unrelated.hasNextPage).toBe(true));
    act(() => {
      void result.current.affected.fetchNextPage();
      void result.current.unrelated.fetchNextPage();
      result.current.close.mutate({ orderId: order.id, result: "RESULT_ARCHIVED" });
    });
    await waitFor(() => expect(factoriesCloseWorkOrder).toHaveBeenCalledTimes(1));
    act(() => {
      applyWorkOrderToListCaches(client, organizationId, factoryId, "open-1", {
        id: "open-1",
        state: "STATE_OPEN",
        title: "Title from websocket",
      });
    });
    archived = true;
    act(finish);
    await waitFor(() => expect(result.current.close.isSuccess).toBe(true));
    act(() => {
      stalePage.resolve(ordersPage([{ id: "draft-2" }]));
      unrelatedPage.resolve({ data: { orders: [{ id: "open-2" }], hasNextPage: false, totalCount: 2 } });
    });

    await waitFor(() => expect(result.current.affected.orders.map(({ id }) => id)).toEqual(["draft-2", "draft-3"]));
    await waitFor(() => expect(result.current.unrelated.orders.map(({ id }) => id)).toEqual(["open-1", "open-2"]));
    expect(result.current.unrelated.orders[0]?.title).toBe("Title from websocket");
    expect(
      factoriesListWorkOrders.mock.calls
        .map(([input]) => input.query)
        .filter((query) => query.states.includes("STATE_OPEN"))
        .map((query) => [query.beforeId, query.limit]),
    ).toEqual([
      [undefined, 2],
      ["open-1", 2],
    ]);
  });

  it("loads from the retained boundary when the only new card moves and its timestamp advances", async () => {
    const { client, wrapper } = archiveScenario();
    const next = deferred<{ data: { orders: { id: string }[]; hasNextPage: boolean } }>();
    const first = { id: "first" };
    factoriesListWorkOrders
      .mockResolvedValueOnce({ data: { orders: [first], hasNextPage: true } })
      .mockReturnValueOnce(next.promise)
      .mockImplementation(({ query }) =>
        Promise.resolve(ordersPage([query.beforeId === "first" ? { id: "last" } : first])),
      );
    const { result } = renderHook(() => useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_BACKLOG_STATES, 1), {
      wrapper,
    });
    await waitFor(() => expect(result.current.hasNextPage).toBe(true));
    await act(async () => {
      const loading = result.current.fetchNextPage();
      applyWorkOrderToListCaches(client, organizationId, factoryId, "moved", {
        id: "moved",
        state: "STATE_OPEN",
        updatedAt: "2026-02-01T00:00:00Z",
      });
      next.resolve({ data: { orders: [{ id: "moved" }], hasNextPage: true } });
      await loading;
    });

    await waitFor(() => expect(result.current.isFetchingNextPage).toBe(false));
    expect(result.current.orders).toEqual([{ id: "first" }]);
    expect(result.current.hasNextPage).toBe(true);
    await act(async () => {
      await result.current.fetchNextPage();
    });
    await waitFor(() => expect(result.current.orders).toEqual([{ id: "first" }, { id: "last" }]));
    expect(factoriesListWorkOrders.mock.calls[2]?.[0].query.beforeId).toBe("first");
  });

  it("keeps a fetched card that is newer than a queued update that moved it out of the filter", async () => {
    const { client, wrapper } = archiveScenario();
    const fresh = { id: "first", title: "From server", updatedAt: "2026-01-01T00:00:00.000002Z" };
    const refetch = deferred<ReturnType<typeof ordersPage>>();
    factoriesListWorkOrders.mockResolvedValueOnce(ordersPage([{ id: "first" }])).mockReturnValueOnce(refetch.promise);
    const { result } = renderHook(() => useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_BACKLOG_STATES, 1), {
      wrapper,
    });
    await waitFor(() => expect(result.current.orders).toEqual([{ id: "first" }]));
    await act(async () => {
      const refreshing = client.invalidateQueries({
        queryKey: factoryQueryKeys.workOrdersPagePrefix(organizationId, factoryId),
      });
      applyWorkOrderToListCaches(client, organizationId, factoryId, "first", {
        id: "first",
        state: "STATE_OPEN",
        title: "From websocket",
        updatedAt: "2026-01-01T00:00:00.000001Z",
      });
      refetch.resolve(ordersPage([fresh]));
      await refreshing;
    });

    await waitFor(() => expect(result.current.orders).toEqual([fresh]));
  });
});
