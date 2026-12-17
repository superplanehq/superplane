import type { FactoriesWorkOrder, FactoriesWorkOrderState, FactoriesWorkOrderSummary } from "@/api-client";
import type { InfiniteData, Query, QueryClient } from "@tanstack/react-query";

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
  type WorkOrdersPageCursor,
  type WorkOrdersPageQuery,
} from "@/pages/factories/lib/workOrderListPagination";
import { boardOrderIsNewer, isNewerTimestamp, patchedWorkOrder } from "./workOrderListSummary";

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
): void {
  const key = workOrdersListKey(organizationId, factoryId);
  const boards = queryClient
    .getQueryCache()
    .findAll({ queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId) });
  const listOrder = queryClient.getQueryData<FactoriesWorkOrderSummary[]>(key)?.find(({ id }) => id === orderId);
  const detail = queryClient.getQueryData<FactoriesWorkOrder>([...key, orderId]);
  if ([listOrder, detail].some((order) => isNewerTimestamp(order?.updatedAt, described.updatedAt))) return;
  if (boards.some((board) => boardOrderIsNewer(board.state.data as BoardPages, orderId, described.updatedAt))) return;
  queryClient.setQueryData<FactoriesWorkOrderSummary[]>(key, (orders) =>
    patchCachedWorkOrderList(orders, orderId, described),
  );

  for (const query of boards) {
    const current = query.state.data as BoardPages | undefined;
    const next = replayBoardUpdates(query, current, [[orderId, described]]);
    recordBoardUpdate(query, orderId, described);
    if (!next || next === current) continue;
    queryClient.setQueryData(query.queryKey, next);
    if (needsBoardStart(next) && !activeBoardFetch(query)) {
      void queryClient.invalidateQueries({ queryKey: query.queryKey, exact: true }, { cancelRefetch: false });
    }
  }
}

function recordBoardUpdate(query: Query, id: string, order: FactoriesWorkOrder) {
  const pending = activeBoardFetch(query);
  if (!pending || pending.archives.has(id)) return;
  if (isNewerTimestamp(pending.updates.get(id)?.updatedAt, order.updatedAt)) return;
  pending.updates.set(id, order);
  pending.updateRevision++;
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

type BoardPages = InfiniteData<WorkOrdersPage, WorkOrdersPageCursor | undefined>;
type FetchBoardPage = (
  cursor: WorkOrdersPageCursor | undefined,
  signal: AbortSignal,
  limit?: number,
) => Promise<WorkOrdersPage>;
type BoardFetchState = {
  signal: AbortSignal;
  archives: Map<string, boolean>;
  archiveChecks: boolean[];
  updates: Map<string, FactoriesWorkOrder>;
  updateRevision: number;
  fetched?: BoardPages;
  pageCount: number;
};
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
    updateRevision: 0,
    pageCount: data?.pages.length ?? 0,
  };
  archivesDuringFetch.set(query, pending);
  return pending;
}

async function refreshArchivedPageSuffix(
  data: BoardPages,
  firstStale: number,
  nextPage: WorkOrdersPage | undefined,
  signal: AbortSignal,
  fetchPage: FetchBoardPage,
) {
  const pages = data.pages.slice(0, firstStale);
  const pageParams = data.pageParams.slice(0, firstStale);
  let count: number | undefined;
  for (let i = firstStale; i < data.pages.length && !signal.aborted; i++) {
    const cursor = nextPage ? data.pageParams[0] : getWorkOrdersNextPageParam(pages.at(-1));
    if (i > 0 && !cursor) break;
    const page = await fetchPage(cursor, signal);
    count = page.totalCount;
    pages.push(page);
    pageParams.push(cursor);
  }
  return { data: { pages, pageParams }, count };
}

function appendToCurrentPages(query: Query, data: BoardPages): BoardPages {
  // The next-page request captured the loaded pages before intervening writes.
  const current = query.state.data as BoardPages;
  return { pages: [...current.pages, ...data.pages], pageParams: [...current.pageParams, ...data.pageParams] };
}

async function refreshArchivedPageCount(
  data: BoardPages,
  forward: boolean,
  signal: AbortSignal,
  fetchPage: FetchBoardPage,
) {
  const [first, second] = data.pages;
  if (first?.totalCount === undefined) return {};
  if (!forward && !second && !first.hasNextPage) {
    return { data: { ...data, pages: [{ ...first, totalCount: first.orders.length }] } };
  }
  // An unloaded archived task can affect the total even when no row is stale.
  return { count: (await fetchPage(undefined, signal, 1)).totalCount };
}

// TanStack's options type describes one page, but the infinite-query persister
// wraps the whole fetch. Reconcile before it commits the result to the cache.
export async function reconcileWorkOrderPageFetch<T>(
  fetch: () => T | Promise<T>,
  query: Query,
  signal: AbortSignal,
  fetchPage: FetchBoardPage,
): Promise<T> {
  const pending = archiveFetchState(query, signal);
  const forward = query.state.fetchMeta?.fetchMore?.direction === "forward";
  const fetched = pending.fetched ?? ((await fetch()) as BoardPages);
  pending.fetched = fetched;
  let nextPage = forward && pending.pageCount > 0 ? fetched.pages[pending.pageCount] : undefined;
  const data = nextPage ? { pages: [nextPage], pageParams: [fetched.pageParams.at(-1)] } : fetched;
  let repair: BoardRepair = { data, checked: 0, countRevision: 0 };
  let restarted = false;
  while (!signal.aborted) {
    if (repair.checked < pending.archiveChecks.length || countNeedsRefresh(repair, pending)) {
      repair = await repairBoard(repair, pending, nextPage, fetchPage);
      continue;
    }
    const combined = nextPage ? appendToCurrentPages(query, repair.data) : repair.data;
    const replayed = replayBoardUpdates(query, combined, pending.updates)!;
    if (restarted || !needsBoardStart(replayed)) {
      pending.fetched = undefined;
      return withBoardTotal(replayed, repair.count) as T;
    }
    // Restart when no retained page can supply a cursor.
    restarted = true;
    nextPage = undefined;
    const countRevision = pending.updateRevision;
    const first = await fetchPage(undefined, signal);
    repair = { ...repair, data: { pages: [first], pageParams: [undefined] }, count: first.totalCount, countRevision };
  }
  return fetched as T;
}

type BoardRepair = { data: BoardPages; checked: number; countRevision: number; count?: number };

function countNeedsRefresh(repair: BoardRepair, pending: BoardFetchState) {
  return repair.count !== undefined && repair.countRevision !== pending.updateRevision;
}

async function repairBoard(
  repair: BoardRepair,
  pending: BoardFetchState,
  nextPage: WorkOrdersPage | undefined,
  fetchPage: FetchBoardPage,
): Promise<BoardRepair> {
  const { data } = repair;
  const checked = pending.archiveChecks.length;
  const countRevision = pending.updateRevision;
  if (repair.checked === checked) {
    // An update that arrived after the request started may not be in its total.
    return { ...repair, countRevision, count: (await fetchPage(undefined, pending.signal, 1)).totalCount };
  }
  const stale = data.pages.findIndex((page) => page.orders.some(({ id }) => id && pending.archives.has(id)));
  const mayChangeCount = pending.archiveChecks.slice(repair.checked).some(Boolean);
  const result =
    stale >= 0
      ? await refreshArchivedPageSuffix(data, stale, nextPage, pending.signal, fetchPage)
      : mayChangeCount
        ? await refreshArchivedPageCount(data, Boolean(nextPage), pending.signal, fetchPage)
        : {};
  return {
    ...repair,
    ...result,
    checked,
    countRevision: result.count === undefined ? repair.countRevision : countRevision,
  };
}

function replayBoardUpdates(
  query: Query,
  data: BoardPages | undefined,
  updates: Iterable<[string, FactoriesWorkOrder]>,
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
