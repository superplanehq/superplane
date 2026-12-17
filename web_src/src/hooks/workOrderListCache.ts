import type { FactoriesWorkOrder, FactoriesWorkOrderState, FactoriesWorkOrderSummary } from "@/api-client";
import type { InfiniteData, Query, QueryClient } from "@tanstack/react-query";
import {
  appendBoardPages,
  refreshAfterBoardRepair,
  repairBoard,
  type BoardFetchState,
  type BoardPages,
  type BoardRepair,
  type FetchBoardPage,
} from "./workOrderBoardRepair";
import { boardOptimisticMoves, recordOptimisticBoardMove } from "./workOrderBoardOptimistic";

import {
  factoryWorkOrdersPagePrefix,
  flattenWorkOrdersPages,
  getWorkOrdersNextPageParam,
  needsBoardStart,
  shiftPagesTotalCount,
  trimEmptyBoardTail,
  withBoardTotal,
  workOrderMatchesPageQuery,
  workOrdersPageQueryFromKey,
  type WorkOrdersPage,
  type WorkOrdersPageQuery,
} from "@/pages/factories/lib/workOrderListPagination";
import {
  boardOrderIsNewer,
  isNewerTimestamp,
  newerSnapshot,
  patchedWorkOrder,
  preserveNewerRows,
} from "./workOrderListSummary";

function workOrdersListKey(organizationId: string, factoryId: string) {
  return ["factories", organizationId, factoryId, "work-orders"] as const;
}

export function patchCachedWorkOrderList(
  orders: FactoriesWorkOrderSummary[] | undefined,
  orderId: string,
  described: FactoriesWorkOrder,
): FactoriesWorkOrderSummary[] | undefined {
  if (!orders) {
    return orders;
  }
  const index = orders.findIndex((order) => order.id === orderId);
  if (index < 0) {
    return [patchedWorkOrder({ id: described.id ?? orderId }, described), ...orders];
  }
  return orders.map((order) => (order.id === orderId ? patchedWorkOrder(order, described) : order));
}

function pageIncludesState(states: readonly string[], state: FactoriesWorkOrderState | undefined): boolean {
  return Boolean(state && states.includes(state));
}

function pageIncludesResults(results: readonly string[], result: FactoriesWorkOrder["result"]): boolean {
  if (results.length === 0) {
    return true;
  }
  return Boolean(result && results.includes(result));
}

export function workOrdersPageStatesFromKey(queryKey: readonly unknown[]): FactoriesWorkOrderState[] {
  const joined = queryKey[4];
  if (typeof joined !== "string" || joined.length === 0) {
    return [];
  }
  return joined.split(",") as FactoriesWorkOrderState[];
}

function orderIsOnLoadedPages(pages: readonly WorkOrdersPage[] | undefined, orderId: string): boolean {
  return pages?.some((page) => pageContainsWorkOrder(page, orderId)) ?? false;
}

function loadedWorkOrderPagesAreComplete(pages: readonly WorkOrdersPage[]): boolean {
  const last = pages.at(-1);
  return last !== undefined && !last.hasNextPage;
}

function describedOrderBelongsOnPage(
  described: FactoriesWorkOrder,
  states: readonly FactoriesWorkOrderState[],
  query: WorkOrdersPageQuery,
): boolean {
  return (
    pageIncludesState(states, described.state) &&
    pageIncludesResults(query.results, described.result) &&
    workOrderMatchesPageQuery(described, query)
  );
}

export function patchCachedWorkOrderPages(
  data: InfiniteData<WorkOrdersPage> | undefined,
  orderId: string,
  described: FactoriesWorkOrder,
  states: readonly FactoriesWorkOrderState[],
  query: WorkOrdersPageQuery = { unassigned: false, results: [] },
): InfiniteData<WorkOrdersPage> | undefined {
  if (!data) {
    return data;
  }
  if (boardOrderIsNewer(data, orderId, described.updatedAt)) return data;

  const belongs = describedOrderBelongsOnPage(described, states, query);
  const exists = orderIsOnLoadedPages(data.pages, orderId);

  if (!belongs) {
    if (!exists) {
      return data;
    }
    return {
      ...data,
      pages: shiftPagesTotalCount(
        data.pages.map((page) => ({ ...page, orders: withoutWorkOrder(page.orders, orderId) })),
        -1,
      ),
    };
  }

  if (exists) {
    return {
      ...data,
      pages: data.pages.map((page) => ({
        ...page,
        orders: page.orders.map((order) => (order.id === orderId ? patchedWorkOrder(order, described) : order)),
      })),
    };
  }

  const [first, ...rest] = data.pages;
  if (!first) {
    return {
      ...data,
      pages: [{ orders: [patchedWorkOrder({ id: described.id ?? orderId }, described)], hasNextPage: false }],
    };
  }

  const totalDelta = loadedWorkOrderPagesAreComplete(data.pages) ? 1 : 0;
  return {
    ...data,
    pages: shiftPagesTotalCount(
      [
        {
          ...first,
          orders: [patchedWorkOrder({ id: described.id ?? orderId }, described), ...first.orders],
        },
        ...rest,
      ],
      totalDelta,
    ),
  };
}

export function pageKeysWithUnknownWorkOrderMembership(
  queryClient: QueryClient,
  organizationId: string,
  factoryId: string,
  orderId: string,
  described?: FactoriesWorkOrder,
): ReadonlyArray<readonly unknown[]> {
  const keys: Array<readonly unknown[]> = [];
  for (const query of queryClient.getQueryCache().findAll({
    queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId),
  })) {
    const data = queryClient.getQueryData<InfiniteData<WorkOrdersPage>>(query.queryKey);
    if (!data || data.pages.length === 0) {
      continue;
    }
    if (loadedWorkOrderPagesAreComplete(data.pages) || orderIsOnLoadedPages(data.pages, orderId)) {
      continue;
    }
    if (
      described &&
      !describedOrderBelongsOnPage(
        described,
        workOrdersPageStatesFromKey(query.queryKey),
        workOrdersPageQueryFromKey(query.queryKey),
      )
    ) {
      continue;
    }
    keys.push(query.queryKey);
  }
  return keys;
}

export function applyWorkOrderToListCaches(
  queryClient: QueryClient,
  organizationId: string,
  factoryId: string,
  orderId: string,
  described: FactoriesWorkOrder,
) {
  return syncWorkOrderListCaches(queryClient, workOrdersListKey(organizationId, factoryId), orderId, described);
}

export function applyOptimisticWorkOrderToListCaches(
  queryClient: QueryClient,
  organizationId: string,
  factoryId: string,
  orderId: string,
  described: FactoriesWorkOrder,
) {
  const source = syncWorkOrderListCaches(
    queryClient,
    workOrdersListKey(organizationId, factoryId),
    orderId,
    described,
    true,
  );
  if (source === "incoming")
    return recordOptimisticBoardMove(queryClient, organizationId, factoryId, orderId, described);
}

function syncWorkOrderListCaches(
  queryClient: QueryClient,
  key: ReturnType<typeof workOrdersListKey>,
  orderId: string,
  described: FactoriesWorkOrder,
  optimistic = false,
) {
  const [, organizationId, factoryId] = key;
  const boards = queryClient
    .getQueryCache()
    .findAll({ queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId) });
  const detail = queryClient.getQueryData<FactoriesWorkOrder | null>([...key, orderId]);
  if (detail === null || boards.some((query) => activeBoardFetch(query)?.archives.has(orderId))) return;

  const listOrder = queryClient.getQueryData<FactoriesWorkOrderSummary[]>(key)?.find(({ id }) => id === orderId);
  const previous = newestBoardSnapshot(boards, orderId, newerSnapshot(detail, listOrder));
  const order = newerSnapshot(described, previous) ?? described;
  queryClient.setQueryData<FactoriesWorkOrderSummary[]>(key, (orders) =>
    patchCachedWorkOrderList(orders, orderId, order),
  );

  for (const query of boards) {
    const current = query.state.data as BoardPages | undefined;
    if (!optimistic) recordBoardUpdate(query, current, orderId, order, previous);
    const next = replayBoardUpdates(query, current, [[orderId, order]]);
    if (!next || next === current) continue;
    queryClient.setQueryData(query.queryKey, next);
    if (!optimistic && needsBoardStart(next) && !activeBoardFetch(query)) {
      void queryClient.invalidateQueries({ queryKey: query.queryKey, exact: true }, { cancelRefetch: false });
    }
  }
  return order === described ? "incoming" : order === detail ? "detail" : "summary";
}

function newestBoardSnapshot(boards: Query[], orderId: string, newest: FactoriesWorkOrderSummary | undefined) {
  for (const query of boards) {
    newest = newerSnapshot(newest, activeBoardFetch(query)?.updates.get(orderId));
    for (const page of (query.state.data as BoardPages | undefined)?.pages ?? []) {
      newest = newerSnapshot(
        newest,
        page.orders.find(({ id }) => id === orderId),
      );
    }
  }
  return newest;
}

function recordBoardUpdate(
  query: Query,
  current: BoardPages | undefined,
  id: string,
  order: FactoriesWorkOrderSummary,
  previous: FactoriesWorkOrderSummary | undefined,
) {
  const pending = activeBoardFetch(query);
  if (!pending) return;
  const states = workOrdersPageStatesFromKey(query.queryKey);
  const filters = workOrdersPageQueryFromKey(query.queryKey);
  const prior = pending.updates.get(id) ?? previous;
  const wasMember =
    orderIsOnLoadedPages(current?.pages, id) || Boolean(prior && describedOrderBelongsOnPage(prior, states, filters));
  if (wasMember !== describedOrderBelongsOnPage(order, states, filters)) pending.membershipRevision++;
  pending.updates.set(id, order);
}

function withoutWorkOrder<T extends { id?: string }>(orders: T[], orderId: string): T[] {
  return orders.filter((order) => order.id !== orderId);
}

function pageContainsWorkOrder(page: WorkOrdersPage, orderId: string): boolean {
  return page.orders.some((order) => order.id === orderId);
}

function withoutWorkOrderPages(data: InfiniteData<WorkOrdersPage>, orderId: string): InfiniteData<WorkOrdersPage> {
  const removed = data.pages.some((page) => pageContainsWorkOrder(page, orderId));
  const pages = shiftPagesTotalCount(
    data.pages.map((page) => ({
      ...page,
      orders: withoutWorkOrder(page.orders, orderId),
    })),
    removed ? -1 : 0,
  );
  return trimEmptyBoardTail({ pages, pageParams: data.pageParams });
}

type ArchiveContext = { order: FactoriesWorkOrder; unknownMembershipKeys: ReadonlyArray<readonly unknown[]> };

function recordArchive(query: Query, orderId: string, loaded: boolean, context?: ArchiveContext) {
  const pending = activeBoardFetch(query);
  if (!pending) return;
  // Keep checking for stale rows even when the task does not match the filter.
  const mayChangeCount =
    loaded ||
    !context?.order.state ||
    context.unknownMembershipKeys.includes(query.queryKey) ||
    describedOrderBelongsOnPage(
      context.order,
      workOrdersPageStatesFromKey(query.queryKey),
      workOrdersPageQueryFromKey(query.queryKey),
    );
  const previous = pending.archives.get(orderId);
  if (previous === undefined || (!previous && mayChangeCount)) {
    pending.archives.set(orderId, mayChangeCount);
    pending.archiveChecks.push(mayChangeCount);
  }
  pending.updates.delete(orderId);
}

export function removeWorkOrderFromListCaches(
  queryClient: QueryClient,
  organizationId: string,
  factoryId: string,
  orderId: string,
  archiveContext?: ArchiveContext,
): void {
  boardOptimisticMoves(queryClient, organizationId, factoryId)?.delete(orderId);
  queryClient.setQueryData<FactoriesWorkOrderSummary[]>(workOrdersListKey(organizationId, factoryId), (orders) => {
    if (!orders) {
      return orders;
    }
    return withoutWorkOrder(orders, orderId);
  });

  for (const query of queryClient.getQueryCache().findAll({
    queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId),
  })) {
    const current = queryClient.getQueryData<InfiniteData<WorkOrdersPage>>(query.queryKey);
    const loaded = orderIsOnLoadedPages(current?.pages, orderId);
    recordArchive(query, orderId, loaded, archiveContext);
    if (!current || !loaded) continue;

    const next = withoutWorkOrderPages(current, orderId);
    const before = getWorkOrdersNextPageParam(current.pages.at(-1));
    const after = getWorkOrdersNextPageParam(next.pages.at(-1));
    const interrupted =
      query.state.fetchStatus !== "idle" &&
      query.state.fetchMeta?.fetchMore?.direction === "forward" &&
      before?.beforeId !== after?.beforeId;
    if (interrupted) {
      // Reverting the fetch would also revert websocket writes made since it started.
      void query.cancel({ silent: true });
      query.setState({ fetchStatus: "idle" });
    }
    // A manual success clears TanStack's pre-fetch rollback snapshot while
    // keeping the fetch active. Leaving the board must not restore this task.
    queryClient.setQueryData(query.queryKey, next);
    if (needsBoardStart(next)) {
      void queryClient.invalidateQueries({ queryKey: query.queryKey, exact: true }, { cancelRefetch: false });
    }
    if (interrupted) void resumeArchivePagination(query);
  }
}

async function resumeArchivePagination(query: Query) {
  while (query.isActive() && query.state.fetchStatus !== "idle") {
    if (query.state.fetchMeta?.fetchMore?.direction === "forward") return;
    // Another archive or reconnect can replace the refresh before it settles.
    const ready = query.promise;
    if (!ready) return;
    await ready.catch(() => undefined);
  }
  const data = query.state.data as BoardPages | undefined;
  if (query.isActive() && getWorkOrdersNextPageParam(data?.pages.at(-1))) {
    await query
      .fetch(undefined, { meta: { fetchMore: { direction: "forward" } }, cancelRefetch: false })
      .catch(() => undefined); // The observer exposes a next-page error for retry.
  }
}

const archivesDuringFetch = new WeakMap<Query, BoardFetchState>();

function activeBoardFetch(query: Query) {
  const pending = archivesDuringFetch.get(query);
  if (query.state.fetchStatus !== "idle" && pending && !pending.signal.aborted) return pending;
}

function archiveFetchState(query: Query, signal: AbortSignal) {
  const previous = archivesDuringFetch.get(query);
  if (previous?.signal === signal) return previous;
  const data = query.state.data as BoardPages | undefined;
  const pending: BoardFetchState = {
    signal,
    archives: new Map(),
    archiveChecks: [],
    updates: new Map(),
    membershipRevision: 0,
    pageCount: data?.pages.length ?? 0,
  };
  archivesDuringFetch.set(query, pending);
  return pending;
}

// TanStack's options type describes one page, but the infinite-query persister
// wraps the whole fetch. Reconcile before it commits the result to the cache.
export async function reconcileWorkOrderPageFetch<T>(
  fetch: () => T | Promise<T>,
  query: Query,
  signal: AbortSignal,
  fetchPage: FetchBoardPage,
  getOptimisticMoves?: () => ReadonlyMap<string, FactoriesWorkOrderSummary> | undefined,
): Promise<T> {
  const pending = archiveFetchState(query, signal);
  const forward = query.state.fetchMeta?.fetchMore?.direction === "forward";
  const fetched = pending.fetched ?? ((await fetch()) as BoardPages);
  pending.fetched = fetched;
  let nextPage = forward && pending.pageCount > 0 ? fetched.pages[pending.pageCount] : undefined;
  let repair: BoardRepair = {
    data: nextPage ? { pages: [nextPage], pageParams: [fetched.pageParams.at(-1)] } : fetched,
    checked: 0,
    countRevision: 0,
  };
  let restarted = false;
  while (!signal.aborted) {
    const outstanding = repairBoard(repair, pending, nextPage, fetchPage);
    if (outstanding) {
      repair = await outstanding;
      continue;
    }
    const fresh = preserveNewerRows(repair.data, query.state.data as BoardPages | undefined);
    const replayed = replayBoardUpdates(query, nextPage ? appendBoardPages(query, fresh) : fresh, pending.updates)!;
    const lostCursor = needsBoardStart(replayed);
    if (restarted || !lostCursor) {
      refreshAfterBoardRepair(query, repair, pending, lostCursor);
      pending.fetched = undefined;
      return replayOptimisticMoves(query, withBoardTotal(replayed, repair.count), pending, getOptimisticMoves?.()) as T;
    }
    // Restart when no retained page can supply a cursor.
    restarted = true;
    nextPage = undefined;
    const countRevision = pending.membershipRevision;
    const first = await fetchPage(undefined, signal);
    repair = { ...repair, data: { pages: [first], pageParams: [undefined] }, count: first.totalCount, countRevision };
  }
  return fetched as T;
}

function replayOptimisticMoves(
  query: Query,
  data: BoardPages,
  pending: BoardFetchState,
  moves?: ReadonlyMap<string, FactoriesWorkOrderSummary>,
) {
  for (const [id, order] of moves ?? []) {
    if (pending.archives.has(id) || isNewerTimestamp(pending.updates.get(id)?.updatedAt, order.updatedAt)) continue;
    data = replayBoardUpdates(query, data, [[id, order]])!;
  }
  return data;
}

function replayBoardUpdates(
  query: Query,
  data: BoardPages | undefined,
  updates: Iterable<[string, FactoriesWorkOrderSummary]>,
) {
  const states = workOrdersPageStatesFromKey(query.queryKey);
  const filters = workOrdersPageQueryFromKey(query.queryKey);
  for (const [id, order] of updates) {
    data = patchCachedWorkOrderPages(data, id, order, states, filters) as BoardPages | undefined;
  }
  return data && trimEmptyBoardTail(data);
}

export function updateWorkOrderListsAfterArchive(
  queryClient: QueryClient,
  organizationId: string,
  factoryId: string,
  orderId: string,
  archiveContext?: ArchiveContext,
): void {
  const pagesToRefresh = new Set([
    ...(archiveContext?.unknownMembershipKeys ?? []),
    ...pageKeysWithUnknownWorkOrderMembership(queryClient, organizationId, factoryId, orderId, archiveContext?.order),
  ]);
  for (const query of queryClient.getQueryCache().findAll({
    queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId),
  })) {
    if (activeBoardFetch(query)) pagesToRefresh.delete(query.queryKey);
  }

  removeWorkOrderFromListCaches(queryClient, organizationId, factoryId, orderId, archiveContext);
  for (const queryKey of pagesToRefresh) {
    void queryClient.invalidateQueries({ queryKey, exact: true }, { cancelRefetch: false });
  }
}

export function cachedWorkOrderFromLists(
  queryClient: QueryClient,
  organizationId: string,
  factoryId: string,
  orderId: string,
): FactoriesWorkOrderSummary | undefined {
  const list =
    queryClient.getQueryData<FactoriesWorkOrderSummary[]>(workOrdersListKey(organizationId, factoryId)) ?? [];
  const fromList = list.find((order) => order.id === orderId);
  if (fromList) {
    return fromList;
  }
  for (const query of queryClient.getQueryCache().findAll({
    queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId),
  })) {
    const data = query.state.data as InfiniteData<WorkOrdersPage> | undefined;
    const match = flattenWorkOrdersPages(data?.pages).find((order) => order.id === orderId);
    if (match) {
      return match;
    }
  }
  return undefined;
}

export function cachedWorkOrderIdsFromLists(
  queryClient: QueryClient,
  organizationId: string,
  factoryId: string,
): string[] {
  const ids = new Set<string>();
  const list =
    queryClient.getQueryData<FactoriesWorkOrderSummary[]>(workOrdersListKey(organizationId, factoryId)) ?? [];
  for (const order of list) {
    if (order.id) {
      ids.add(order.id);
    }
  }
  for (const query of queryClient.getQueryCache().findAll({
    queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId),
  })) {
    const data = query.state.data as InfiniteData<WorkOrdersPage> | undefined;
    for (const order of flattenWorkOrdersPages(data?.pages)) {
      if (order.id) {
        ids.add(order.id);
      }
    }
  }
  return [...ids];
}
