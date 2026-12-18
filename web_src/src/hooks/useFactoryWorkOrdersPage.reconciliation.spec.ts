import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { createElement, type ReactNode } from "react";

import type { FactoriesWorkOrderState, FactoriesWorkOrderSummary } from "@/api-client";
import { BOARD_BACKLOG_STATES } from "@/pages/factories/lib/workOrderListPagination";

const { factoriesListWorkOrders } = vi.hoisted(() => ({ factoriesListWorkOrders: vi.fn() }));
vi.mock("@/api-client", () => ({ factoriesListWorkOrders }));

import { factoryQueryKeys, useFactoryWorkOrdersPage } from "./useFactoryData";
import { recordOptimisticBoardMove } from "./workOrderBoardOptimistic";
import type { BoardPages } from "./workOrderBoardRepair";
import {
  applyWorkOrderToListCaches,
  removeWorkOrderFromListCaches,
  updateWorkOrderListsAfterArchive,
} from "./workOrderListCache";

function page(orders: FactoriesWorkOrderSummary[], hasNextPage = false) {
  return { data: { orders, hasNextPage } };
}

function deferredPage<T = ReturnType<typeof page>>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((finish) => {
    resolve = finish;
  });
  return { promise, resolve };
}

function mountBoard(
  states: readonly FactoriesWorkOrderState[] = BOARD_BACKLOG_STATES,
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
  userId?: string,
) {
  const key = factoryQueryKeys.workOrdersPage("org", "factory", states, { userId });
  const { result } = renderHook(() => useFactoryWorkOrdersPage("org", "factory", states, 2, { userId }), {
    wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
  });
  return { client, key, result, refresh: () => client.invalidateQueries({ queryKey: key }) };
}

describe("board pagination reconciliation", () => {
  beforeEach(() => {
    factoriesListWorkOrders.mockReset();
  });

  it("does not cancel an archive refresh to fetch a page with the old cursor", async () => {
    const before = page([{ id: "archived" }], true);
    const after = page([{ id: "remaining" }], true);
    const refreshing = deferredPage();
    factoriesListWorkOrders
      .mockResolvedValueOnce(before)
      .mockReturnValueOnce(refreshing.promise)
      .mockResolvedValue(page([]));
    const { client, result } = mountBoard();
    await waitFor(() => expect(result.current.hasNextPage).toBe(true));
    act(() => updateWorkOrderListsAfterArchive(client, "org", "factory", "unloaded"));
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(2));

    await act(async () => {
      const next = result.current.fetchNextPage();
      refreshing.resolve(after);
      await next;
    });

    expect(factoriesListWorkOrders).toHaveBeenCalledTimes(2);
    await waitFor(() => expect(result.current.orders).toEqual(after.data.orders));
    await act(async () => {
      await result.current.fetchNextPage();
    });
    expect(factoriesListWorkOrders.mock.calls[2]?.[0].query.beforeId).toBe("remaining");
  });

  const countRepairScenarios = ["repair", "superseded", "busy", "failed refresh"];
  it.each(countRepairScenarios)("recovers a superseded count repair: %s", async (scenario) => {
    const first = { id: "first" };
    const initial = {
      data: { orders: [first, { id: "second" }, { id: "third" }], hasNextPage: true, totalCount: 5 },
    };
    const stale = deferredPage<typeof initial>();
    const repair = deferredPage<typeof initial>();
    const recount = deferredPage<typeof initial>();
    const followUpCount = deferredPage<typeof initial>();
    const lastAttempt = deferredPage<typeof initial>();
    factoriesListWorkOrders
      .mockResolvedValueOnce(initial)
      .mockReturnValueOnce(stale.promise)
      .mockReturnValueOnce(repair.promise)
      .mockReturnValueOnce(recount.promise)
      .mockReturnValueOnce(followUpCount.promise)
      .mockImplementationOnce(() =>
        scenario === "failed refresh" ? Promise.reject(new Error("Could not refresh tasks")) : lastAttempt.promise,
      )
      .mockResolvedValueOnce({ data: { orders: [first], hasNextPage: false, totalCount: 1 } });
    const { client, key, result, refresh } = mountBoard();
    await waitFor(() => expect(result.current.totalCount).toBe(5));
    act(() => {
      if (scenario === "failed refresh")
        client.setQueryData<BoardPages>(key, (data) => data && { ...data, countedUpdates: { second: null } });
      void refresh();
      removeWorkOrderFromListCaches(client, "org", "factory", "unloaded");
      stale.resolve(initial);
    });
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(3));
    act(() => {
      applyWorkOrderToListCaches(client, "org", "factory", "second", { state: "STATE_OPEN" });
      repair.resolve({ data: { ...initial.data, totalCount: 4 } });
    });
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(4));
    act(() => {
      applyWorkOrderToListCaches(client, "org", "factory", "third", { state: "STATE_OPEN" });
      recount.resolve({ data: { ...initial.data, totalCount: 3 } });
    });
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(5));
    if (scenario === "superseded" || scenario === "failed refresh") {
      await act(async () => {
        lastAttempt.resolve({ data: { orders: [first], hasNextPage: false, totalCount: 1 } });
        await refresh();
        followUpCount.resolve({ data: { ...initial.data, totalCount: 2 } });
      });
      await waitFor(() => expect(result.current.totalCount).toBe(1));
      expect(factoriesListWorkOrders).toHaveBeenCalledTimes(scenario === "failed refresh" ? 7 : 6);
      return;
    }
    const unloaded = { id: "unloaded-move", state: "STATE_DRAFT" as const };
    client.setQueryData(factoryQueryKeys.workOrderDetail("org", "factory", unloaded.id), unloaded);
    act(() => {
      applyWorkOrderToListCaches(client, "org", "factory", unloaded.id, { ...unloaded, state: "STATE_OPEN" });
      followUpCount.resolve({ data: { ...initial.data, totalCount: 2 } });
    });
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(6));
    await act(async () => {
      const outsideBacklog = { state: "STATE_OPEN" as const };
      removeWorkOrderFromListCaches(client, "org", "factory", "unrelated", {
        order: outsideBacklog,
        unknownMembershipKeys: [],
      });
      if (scenario === "busy") removeWorkOrderFromListCaches(client, "org", "factory", "another-unloaded");
      lastAttempt.resolve({ data: { orders: [first], hasNextPage: true, totalCount: scenario === "busy" ? 2 : 1 } });
    });
    expect(factoriesListWorkOrders).toHaveBeenCalledTimes(6);
    await waitFor(() => expect(result.current.totalCount).toBe(1));
    expect(result.current.orders).toEqual([first]);
    expect(factoriesListWorkOrders.mock.calls.slice(4).map(([input]) => input.query.limit)).toEqual(
      scenario === "busy" ? [1, 1, 1] : [1, 1],
    );
  });

  it("derives a complete count from replayed rows without a count-only request", async () => {
    const first = { id: "first", state: "STATE_DRAFT" as const };
    const remaining = { ...first, id: "remaining" };
    const full = { data: { orders: [first, remaining], hasNextPage: false, totalCount: 2 } };
    const stale = deferredPage<typeof full>();
    factoriesListWorkOrders.mockResolvedValueOnce(full).mockReturnValueOnce(stale.promise).mockResolvedValue(full);
    const { client, result, refresh } = mountBoard();
    await waitFor(() => expect(result.current.totalCount).toBe(2));
    await act(async () => {
      const refreshing = refresh();
      applyWorkOrderToListCaches(client, "org", "factory", first.id, { ...first, state: "STATE_OPEN" });
      stale.resolve(full);
      await refreshing;
    });
    await waitFor(() => expect(result.current.orders).toEqual([remaining]));
    expect(result.current.totalCount).toBe(1);
    expect(factoriesListWorkOrders).toHaveBeenCalledTimes(2);
  });

  it("repairs an ambiguous source total without refreshing loaded pages, even after the move clears", async () => {
    const task = { id: "task", state: "STATE_DRAFT" as const };
    const dispatched = { ...task, state: "STATE_OPEN" as const, lineDispatches: [{ id: "dispatch" }] };
    const keep = { ...task, id: "keep" };
    const tail = { ...task, id: "tail" };
    factoriesListWorkOrders
      .mockResolvedValueOnce({ data: { orders: [task, keep], hasNextPage: true, totalCount: 4 } })
      .mockResolvedValueOnce({ data: { orders: [tail], hasNextPage: true, totalCount: 3 } })
      .mockResolvedValueOnce({ data: { orders: [keep], hasNextPage: true, totalCount: 3 } });
    const { client, result } = mountBoard();
    await waitFor(() => expect(result.current.totalCount).toBe(4));
    const move = recordOptimisticBoardMove(client, "org", "factory", task.id, { previous: task, order: dispatched });
    await act(async () => {
      await result.current.fetchNextPage();
    });
    act(() => {
      move.confirm(dispatched);
      applyWorkOrderToListCaches(client, "org", "factory", task.id, dispatched);
      removeWorkOrderFromListCaches(client, "org", "factory", task.id, {
        order: dispatched,
        unknownMembershipKeys: [],
      });
    });
    await waitFor(() => expect(result.current.totalCount).toBe(3));
    expect(result.current.orders).toEqual([keep, tail]);
    expect(factoriesListWorkOrders.mock.calls.slice(2).map(([input]) => input.query.limit)).toEqual([1]);
  });

  it("does not count a task twice when an ordinary live update inserted it before dispatch", async () => {
    const task = { id: "task", state: "STATE_DRAFT" as const };
    factoriesListWorkOrders.mockResolvedValueOnce({ data: { orders: [], hasNextPage: false, totalCount: 0 } });
    const { client, result } = mountBoard();
    await waitFor(() => expect(result.current.totalCount).toBe(0));
    act(() => applyWorkOrderToListCaches(client, "org", "factory", task.id, task));
    await waitFor(() => expect(result.current.totalCount).toBe(1));
    act(() => {
      recordOptimisticBoardMove(client, "org", "factory", task.id, {
        previous: task,
        order: { ...task, lineDispatches: [{ line: { id: "line" } }] },
      });
    });
    await waitFor(() => expect(result.current.orders[0]?.lineDispatches).toHaveLength(1));
    expect(result.current.totalCount).toBe(1);
  });

  it.each([0, 2, 3])("recounts a partial assignee column after a task joins and %s requests fail", async (failures) => {
    const first = { id: "first", state: "STATE_OPEN" as const, assignees: [{ id: "alice" }] };
    const task = { ...first, id: "task" };
    factoriesListWorkOrders.mockResolvedValueOnce({ data: { orders: [first], hasNextPage: true, totalCount: 3 } });
    for (let i = 0; i < failures; i++) factoriesListWorkOrders.mockResolvedValueOnce(page([first], true));
    const recovered = { data: { orders: [task], hasNextPage: true, totalCount: 4 } };
    if (failures < 3) factoriesListWorkOrders.mockResolvedValueOnce(recovered);
    const { client, result } = mountBoard(["STATE_OPEN"], undefined, "alice");
    await waitFor(() => expect(result.current.totalCount).toBe(3));
    applyWorkOrderToListCaches(client, "org", "factory", task.id, { ...task, assignees: [{ id: "bob" }] });
    act(() => applyWorkOrderToListCaches(client, "org", "factory", task.id, task));
    if (failures === 3) {
      await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(4), { timeout: 2000 });
      // A fourth automatic request would run after the next backoff interval.
      await new Promise((resolve) => setTimeout(resolve, 1300));
      expect(factoriesListWorkOrders).toHaveBeenCalledTimes(4);
      expect(result.current.totalCount).toBeNull();
      factoriesListWorkOrders.mockResolvedValueOnce(recovered);
      act(() => applyWorkOrderToListCaches(client, "org", "factory", first.id, { ...first, title: "Updated" }));
    }
    await waitFor(() => expect(result.current.totalCount).toBe(4), { timeout: 2000 });
    expect(result.current.orders.map(({ id }) => id)).toEqual([task.id, first.id]);
    expect(factoriesListWorkOrders.mock.calls.slice(1).map(([input]) => input.query.limit)).toEqual(
      Array(failures + 1).fill(1),
    );
  });

  const archiveScenarios = ["idle", "pending", "interrupted", "terminal"];
  it.each(archiveScenarios)("repairs an unknown archived row's total: %s", async (scenario) => {
    const first = { id: "first", state: "STATE_DRAFT" as const };
    const task = { ...first, id: "task" };
    const loading = deferredPage<never>();
    const pageError = new Error("Could not load more tasks");
    factoriesListWorkOrders.mockResolvedValueOnce({
      data: {
        orders: scenario === "terminal" ? [first] : scenario === "interrupted" ? [first, task] : [task, first],
        hasNextPage: true,
        totalCount: 4,
      },
    });
    if (scenario === "terminal")
      factoriesListWorkOrders.mockResolvedValueOnce({ data: { orders: [task], hasNextPage: false, totalCount: 4 } });
    if (scenario === "pending") factoriesListWorkOrders.mockRejectedValueOnce(pageError);
    if (scenario === "interrupted")
      factoriesListWorkOrders.mockReturnValueOnce(loading.promise).mockRejectedValueOnce(pageError);
    factoriesListWorkOrders.mockResolvedValueOnce({ data: { orders: [first], hasNextPage: true, totalCount: 3 } });
    const { client, key, result } = mountBoard();
    await waitFor(() => expect(result.current.totalCount).toBe(4));
    const loadMore = result.current.fetchNextPage;
    if (scenario === "terminal") await act(() => loadMore());
    act(() => client.setQueryData<BoardPages>(key, (data) => data && { ...data, countedUpdates: { task: null } }));
    await waitFor(() => expect(result.current.totalCount).toBeNull());

    act(() => {
      if (scenario !== "idle") void loadMore();
      updateWorkOrderListsAfterArchive(client, "org", "factory", task.id);
    });

    await waitFor(() => expect(result.current.totalCount).toBe(3));
    expect(result.current.orders).toEqual([first]);
    expect(result.current.isFetchNextPageError).toBe(scenario === "pending" || scenario === "interrupted");
    expect(result.current.hasNextPage).toBe(scenario !== "terminal");
    if (scenario === "interrupted") expect(factoriesListWorkOrders.mock.calls[2]?.[0].query.beforeId).toBe(first.id);
    expect(factoriesListWorkOrders.mock.calls.at(-1)?.[0].query.limit).toBe(1);
  });

  it.each(["insert", "move", "archive"])(
    "keeps the loaded page and hides a stale count after a failed %s recount",
    async (kind) => {
      const task = { id: "task", state: "STATE_DRAFT" as const };
      const first = { ...task, id: "first" };
      const last = { ...task, id: "last" };
      const terminal = { data: { orders: [last], hasNextPage: false, totalCount: 4 } };
      const loading = deferredPage<typeof terminal>();
      const recount = deferredPage<typeof terminal>();
      factoriesListWorkOrders
        .mockResolvedValueOnce({
          data: { orders: kind === "insert" ? [first] : [task, first], hasNextPage: true, totalCount: 4 },
        })
        .mockReturnValueOnce(loading.promise)
        .mockRejectedValueOnce(new Error("Could not recount tasks"))
        .mockReturnValueOnce(recount.promise);
      const { client, result } = mountBoard();
      await waitFor(() => expect(result.current.totalCount).toBe(4));
      await act(async () => {
        const next = result.current.fetchNextPage();
        if (kind === "insert") applyWorkOrderToListCaches(client, "org", "factory", task.id, task);
        else if (kind === "move")
          applyWorkOrderToListCaches(client, "org", "factory", task.id, { state: "STATE_OPEN" });
        else updateWorkOrderListsAfterArchive(client, "org", "factory", task.id);
        loading.resolve(terminal);
        await next;
      });
      await waitFor(() =>
        expect(result.current.orders).toEqual(kind === "insert" ? [task, first, last] : [first, last]),
      );
      expect(result.current.totalCount).toBeNull();
      expect(result.current.isFetchNextPageError).toBe(false);
      expect(result.current.hasNextPage).toBe(false);

      const totalCount = kind === "insert" ? 5 : 3;
      act(() => recount.resolve({ data: { orders: [first], hasNextPage: true, totalCount } }));
      await waitFor(() => expect(result.current.totalCount).toBe(totalCount));
    },
  );

  it("keeps the partial Done total when the live cache removes a reopened task", async () => {
    const task = { id: "task", state: "STATE_DRAFT" as const };
    const confirmed = { ...task, state: "STATE_OPEN" as const, updatedAt: "2026-01-01T00:00:00Z" };
    const done = { ...confirmed, state: "STATE_CLOSED" as const, updatedAt: "2026-01-02T00:00:00Z" };
    const reopened = { ...confirmed, updatedAt: "2026-01-03T00:00:00Z" };
    const other = { ...done, id: "other" };
    factoriesListWorkOrders
      .mockResolvedValueOnce({ data: { orders: [other], hasNextPage: true, totalCount: 4 } })
      .mockImplementationOnce(() => new Promise(() => {}))
      .mockResolvedValueOnce({ data: { orders: [done, other], hasNextPage: true, totalCount: 5 } });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    recordOptimisticBoardMove(client, "org", "factory", task.id, { previous: task, order: confirmed }).confirm(
      confirmed,
    );
    const { result, refresh } = mountBoard(["STATE_CLOSED"], client);
    await waitFor(() => expect(result.current.totalCount).toBe(4));
    act(() => applyWorkOrderToListCaches(client, "org", "factory", task.id, done));
    await waitFor(() => expect(factoriesListWorkOrders.mock.calls[1]?.[0].query.limit).toBe(1));
    await act(async () => {
      await refresh();
    });
    await waitFor(() => expect(result.current.totalCount).toBe(5));
    act(() => applyWorkOrderToListCaches(client, "org", "factory", task.id, reopened));
    await waitFor(() => expect(result.current.orders).toEqual([other]));
    expect(result.current.totalCount).toBe(4);
    expect(factoriesListWorkOrders.mock.calls.map(([input]) => input.query.limit)).toEqual([2, 1, 2]);
  });

  it("subtracts a replayed departure from the raw count even after the dispatch overlay clears", async () => {
    const task = { id: "task", state: "STATE_DRAFT" as const, updatedAt: "2026-01-01T00:00:00Z" };
    const other = { ...task, id: "other" };
    const first = { data: { orders: [task, other], hasNextPage: true, totalCount: 4 } };
    const refreshing = deferredPage<typeof first>();
    const recounting = deferredPage<typeof first>();
    factoriesListWorkOrders
      .mockResolvedValueOnce(first)
      .mockReturnValueOnce(refreshing.promise)
      .mockReturnValueOnce(recounting.promise)
      .mockImplementation(() => new Promise(() => {}));
    const { client, result, refresh } = mountBoard();
    await waitFor(() => expect(result.current.totalCount).toBe(4));
    const latest = { ...task, state: "STATE_OPEN" as const, updatedAt: "2026-01-02T00:00:00Z" };
    const move = recordOptimisticBoardMove(client, "org", "factory", task.id, { previous: task, order: latest });
    act(() => {
      void refresh();
      const unrelated = { ...task, id: "unloaded" };
      client.setQueryData(factoryQueryKeys.workOrderDetail("org", "factory", unrelated.id), unrelated);
      applyWorkOrderToListCaches(client, "org", "factory", unrelated.id, { ...unrelated, state: "STATE_OPEN" });
      refreshing.resolve(first);
    });
    await waitFor(() => expect(factoriesListWorkOrders.mock.calls[2]?.[0].query.limit).toBe(1));
    await act(async () => {
      move.confirm(latest);
      applyWorkOrderToListCaches(client, "org", "factory", task.id, latest);
      move.clear();
      recounting.resolve({ data: { ...first.data, orders: [task], totalCount: 3 } });
    });
    await waitFor(() => expect(result.current.orders).toEqual([other]));
    await waitFor(() => expect(result.current.totalCount).toBe(2));
  });

  it("keeps the latest server total when a terminal cursor page overlaps earlier rows", async () => {
    const first = { id: "first" };
    const cursor = { id: "cursor" };
    const last = { id: "last" };
    factoriesListWorkOrders
      .mockResolvedValueOnce({ data: { orders: [first, cursor], hasNextPage: true, totalCount: 3 } })
      .mockResolvedValueOnce({ data: { orders: [first, last], hasNextPage: false, totalCount: 4 } })
      .mockResolvedValueOnce({ data: { orders: [first, cursor], hasNextPage: true, totalCount: 4 } })
      .mockResolvedValueOnce({ data: { orders: [first, last], hasNextPage: false, totalCount: 5 } });
    const { result, refresh } = mountBoard();
    await waitFor(() => expect(result.current.hasNextPage).toBe(true));
    await act(async () => {
      await result.current.fetchNextPage();
    });
    await waitFor(() => expect(result.current.totalCount).toBe(4));
    expect(result.current.hasNextPage).toBe(false);
    expect(result.current.orders).toEqual([first, cursor, last]);
    await act(async () => {
      await refresh();
    });
    await waitFor(() => expect(result.current.totalCount).toBe(5));
    expect(result.current.orders).toEqual([first, cursor, last]);
  });

  it("refreshes a terminal column when an archive could remove a row skipped by pagination", async () => {
    const first = { id: "first" };
    const cursor = { id: "cursor" };
    const last = { id: "last" };
    factoriesListWorkOrders
      .mockResolvedValueOnce({ data: { orders: [first, cursor], hasNextPage: true, totalCount: 4 } })
      .mockResolvedValueOnce({ data: { orders: [first, last], hasNextPage: false, totalCount: 4 } })
      .mockResolvedValueOnce({ data: { orders: [first, cursor], hasNextPage: true, totalCount: 3 } })
      .mockResolvedValueOnce({ data: { orders: [last], hasNextPage: false, totalCount: 3 } });
    const { client, result } = mountBoard();
    await waitFor(() => expect(result.current.hasNextPage).toBe(true));
    await act(async () => {
      await result.current.fetchNextPage();
    });
    await waitFor(() => expect(result.current.hasNextPage).toBe(false));
    expect(result.current.totalCount).toBe(4);
    expect(result.current.orders).toEqual([first, cursor, last]);

    act(() => updateWorkOrderListsAfterArchive(client, "org", "factory", "skipped"));

    await waitFor(() => expect(result.current.totalCount).toBe(3));
  });

  it("recounts a server total when a known unloaded task leaves during refresh", async () => {
    const unloaded = { id: "unloaded", state: "STATE_DRAFT" as const };
    const first = { data: { orders: [{ id: "first" }], hasNextPage: true, totalCount: 3 } };
    const stale = deferredPage<typeof first>();
    factoriesListWorkOrders
      .mockResolvedValueOnce(first)
      .mockReturnValueOnce(stale.promise)
      .mockResolvedValueOnce({ data: { ...first.data, totalCount: 2 } });
    const { client, result, refresh } = mountBoard();
    await waitFor(() => expect(result.current.totalCount).toBe(3));
    client.setQueryData(factoryQueryKeys.workOrderDetail("org", "factory", unloaded.id), unloaded);
    await act(async () => {
      const refreshing = refresh();
      applyWorkOrderToListCaches(client, "org", "factory", unloaded.id, { ...unloaded, state: "STATE_OPEN" });
      stale.resolve(first);
      await refreshing;
    });
    await waitFor(() => expect(result.current.totalCount).toBe(2));
    expect(result.current.orders).toEqual(first.data.orders);
  });

  it.each([false, true])("bounds cursor recovery when live moves continue=%s", async (continueMoving) => {
    const first = page([{ id: "first" }], true);
    const stale = deferredPage();
    const restart = deferredPage();
    const followUp = deferredPage();
    const followUpRestart = deferredPage();
    factoriesListWorkOrders
      .mockResolvedValueOnce(first)
      .mockReturnValueOnce(stale.promise)
      .mockReturnValueOnce(restart.promise)
      .mockReturnValueOnce(followUp.promise)
      .mockReturnValueOnce(followUpRestart.promise)
      .mockRejectedValueOnce(new Error("Could not reload tasks"))
      .mockResolvedValue(page([{ id: "remaining" }]));
    const { client, result, refresh } = mountBoard();
    await waitFor(() => expect(result.current.hasNextPage).toBe(true));
    act(() => {
      void refresh();
      applyWorkOrderToListCaches(client, "org", "factory", "first", { state: "STATE_OPEN" });
      stale.resolve(first);
    });
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(3));
    act(() => {
      applyWorkOrderToListCaches(client, "org", "factory", "replacement", { state: "STATE_OPEN" });
      restart.resolve(page([{ id: "replacement" }], true));
    });
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(4));
    if (!continueMoving) {
      act(() => followUp.resolve(page([{ id: "remaining" }])));
      await waitFor(() => expect(result.current.orders).toEqual([{ id: "remaining" }]));
      return;
    }
    const query = client
      .getQueryCache()
      .find({ queryKey: factoryQueryKeys.workOrdersPage("org", "factory", BOARD_BACKLOG_STATES) });
    await act(async () => {
      applyWorkOrderToListCaches(client, "org", "factory", "third", { state: "STATE_OPEN" });
      followUp.resolve(page([{ id: "third" }], true));
    });
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(5));
    await act(async () => {
      applyWorkOrderToListCaches(client, "org", "factory", "fourth", { state: "STATE_OPEN" });
      followUpRestart.resolve(page([{ id: "fourth" }], true));
      await query?.promise;
    });
    expect(factoriesListWorkOrders).toHaveBeenCalledTimes(5);
    await waitFor(() => expect(result.current.canRetryFromStart).toBe(true));
    await act(async () => {
      await result.current.fetchNextPage();
    });
    await waitFor(() => expect(result.current.isFetchNextPageError).toBe(true));
    expect(result.current.canRetryFromStart).toBe(true);
    await act(async () => {
      await result.current.fetchNextPage();
    });
    await waitFor(() => expect(result.current.orders).toEqual([{ id: "remaining" }]));
    expect(factoriesListWorkOrders.mock.calls[5]?.[0].query.beforeId).toBeUndefined();
    expect(result.current.canRetryFromStart).toBe(false);
    expect(result.current.isFetchNextPageError).toBe(false);
  });

  it("does not restore an archived card when a delayed save arrives during Load more", async () => {
    const task = { id: "task", state: "STATE_DRAFT" as const };
    const tail = deferredPage();
    factoriesListWorkOrders
      .mockResolvedValueOnce(page([task, { id: "first" }], true))
      .mockReturnValueOnce(tail.promise);
    const { client, result } = mountBoard();
    await waitFor(() => expect(result.current.hasNextPage).toBe(true));
    await act(async () => {
      const loading = result.current.fetchNextPage();
      removeWorkOrderFromListCaches(client, "org", "factory", task.id);
      applyWorkOrderToListCaches(client, "org", "factory", task.id, task);
      tail.resolve(page([{ id: "last" }]));
      await loading;
    });
    await waitFor(() => expect(result.current.orders).toEqual([{ id: "first" }, { id: "last" }]));
  });

  it("keeps the live revision when a delayed save and a stale refresh both finish", async () => {
    const newer = { id: "first", state: "STATE_DRAFT" as const, title: "Current", updatedAt: "2026-01-03T00:00:00Z" };
    const refetch = deferredPage();
    factoriesListWorkOrders.mockResolvedValueOnce(page([newer])).mockReturnValueOnce(refetch.promise);
    const { client, key, result, refresh } = mountBoard();
    await waitFor(() => expect(result.current.orders).toEqual([newer]));
    await act(async () => {
      const refreshing = refresh();
      applyWorkOrderToListCaches(client, "org", "factory", "first", {
        ...newer,
        title: "Delayed save",
        updatedAt: "2026-01-02T00:00:00Z",
      });
      refetch.resolve(page([{ ...newer, title: "Old", updatedAt: "2026-01-01T00:00:00Z" }]));
      await refreshing;
    });
    expect(client.getQueryData(key)).toMatchObject({ pages: [{ orders: [newer] }] });
  });
});
