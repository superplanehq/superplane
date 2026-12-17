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

import {
  factoryQueryKeys,
  useCloseWorkOrder,
  useFactoryBoardWorkOrders,
  useFactoryWorkOrders,
  useFactoryWorkOrdersPage,
} from "./useFactoryData";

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

  function archiveScenario() {
    factoriesListWorkOrders.mockReset();
    factoriesCloseWorkOrder.mockReset();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(factoryQueryKeys.workOrderDetail(organizationId, factoryId, order.id), order);
    function deferArchive(id: string) {
      const response = deferred<{ data: { order: object } }>();
      factoriesCloseWorkOrder.mockReturnValueOnce(response.promise);
      return () =>
        response.resolve({ data: { order: { ...order, id, state: "STATE_CLOSED", result: "RESULT_ARCHIVED" } } });
    }
    return {
      wrapper: createWrapper(client),
      finish: deferArchive(order.id),
      deferArchive,
    };
  }

  it("updates the total for a matching filter that first loads during archive", async () => {
    const { wrapper, finish } = archiveScenario();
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

  it("resumes Load more after a second archive replaces the cursor refresh", async () => {
    const { wrapper, finish, deferArchive } = archiveScenario();
    const finishSecond = deferArchive("second-archive");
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
      const archived = result.current.close.mutateAsync({ orderId: "second-archive", result: "RESULT_ARCHIVED" });
      finishSecond();
      await archived;
      firstRefresh.resolve(ordersPage([{ id: "second-archive" }]));
      staleLoad.resolve(ordersPage([{ id: "second-archive" }]));
    });

    await waitFor(() => expect(result.current.page.orders).toEqual([{ id: "fresh-cursor" }, { id: "next-task" }]));
  });

  it("resumes pending loads from their refreshed cursors", async () => {
    const { wrapper, finish } = archiveScenario();
    const unrelatedPage = deferred<ReturnType<typeof ordersPage>>();
    const stalePage = deferred<ReturnType<typeof ordersPage>>();
    let archived = false;
    factoriesListWorkOrders.mockImplementation(({ query }: { query: { states: string[]; beforeId?: string } }) => {
      if (query.states.includes("STATE_OPEN")) {
        return query.beforeId
          ? unrelatedPage.promise
          : Promise.resolve({ data: { orders: [{ id: "open-1" }], hasNextPage: true } });
      }
      if (query.beforeId === order.id) return stalePage.promise;
      if (query.beforeId === "draft-2") return Promise.resolve(ordersPage([{ id: "draft-3" }]));
      return Promise.resolve({ data: { orders: [archived ? { id: "draft-2" } : order], hasNextPage: true } });
    });

    const { result } = renderHook(
      () => ({
        affected: useFactoryWorkOrdersPage(organizationId, factoryId, BOARD_BACKLOG_STATES, 1),
        unrelated: useFactoryWorkOrdersPage(organizationId, factoryId, ["STATE_OPEN"], 1),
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
    archived = true;
    act(finish);
    await waitFor(() => expect(result.current.close.isSuccess).toBe(true));
    act(() => {
      stalePage.resolve(ordersPage([{ id: "draft-2" }]));
      unrelatedPage.resolve(ordersPage([{ id: "open-2" }]));
    });

    await waitFor(() => expect(result.current.affected.orders.map(({ id }) => id)).toEqual(["draft-2", "draft-3"]));
    await waitFor(() => expect(result.current.unrelated.orders.map(({ id }) => id)).toEqual(["open-1", "open-2"]));
  });
});

describe("useFactoryBoardWorkOrders", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("scopes only the Done page to the line and the selected close result", async () => {
    factoriesListWorkOrders.mockResolvedValue(ordersPage([]));
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderHook(
      () =>
        useFactoryBoardWorkOrders("org-1", "factory-1", {
          userId: "user-1",
          done: { lineId: "line-1", results: ["RESULT_FAILED"] },
        }),
      { wrapper: createWrapper(queryClient) },
    );

    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(3));
    const queries = factoriesListWorkOrders.mock.calls.map(
      (call) => call[0].query as { states?: string[]; lineId?: string; results?: string[] },
    );
    const closed = queries.find((query) => query.states?.[0] === "STATE_CLOSED");
    const draft = queries.find((query) => query.states?.[0] === "STATE_DRAFT");
    const open = queries.find((query) => query.states?.[0] === "STATE_OPEN");

    expect(closed).toEqual(
      expect.objectContaining({
        states: ["STATE_CLOSED"],
        results: ["RESULT_FAILED"],
        lineId: "line-1",
        userId: "user-1",
      }),
    );
    expect(draft).toEqual(expect.objectContaining({ states: ["STATE_DRAFT"], userId: "user-1" }));
    expect(draft?.lineId).toBeUndefined();
    expect(draft?.results).toBeUndefined();
    expect(open?.lineId).toBeUndefined();
    expect(open?.results).toBeUndefined();
  });

  it("does not request Done while the line is unknown", async () => {
    factoriesListWorkOrders.mockResolvedValue(ordersPage([]));
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderHook(() => useFactoryBoardWorkOrders("org-1", "factory-1", { done: { enabled: false } }), {
      wrapper: createWrapper(queryClient),
    });

    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(2));
    const queries = factoriesListWorkOrders.mock.calls.map((call) => call[0].query as { states?: string[] });
    expect(queries.some((query) => query.states?.[0] === "STATE_CLOSED")).toBe(false);
    expect(queries.some((query) => query.states?.[0] === "STATE_DRAFT")).toBe(true);
    expect(queries.some((query) => query.states?.[0] === "STATE_OPEN")).toBe(true);
  });
});
