import type { FactoriesWorkOrder, FactoriesWorkOrderState, FactoriesWorkOrderSummary } from "@/api-client";
import type { InfiniteData, Query, QueryClient } from "@tanstack/react-query";

import {
  factoryWorkOrdersPagePrefix,
  flattenWorkOrdersPages,
  getWorkOrdersNextPageParam,
  workOrderMatchesPageQuery,
  workOrdersPageQueryFromKey,
  type WorkOrdersPage,
  type WorkOrdersPageCursor,
  type WorkOrdersPageQuery,
} from "@/pages/factories/lib/workOrderListPagination";
import { patchedWorkOrder } from "./workOrderListSummary";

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

function shiftPageTotalCount(page: WorkOrdersPage, delta: number): WorkOrdersPage {
  if (page.totalCount === undefined || delta === 0) {
    return page;
  }
  return { ...page, totalCount: Math.max(0, page.totalCount + delta) };
}

function shiftPagesTotalCount(pages: WorkOrdersPage[], delta: number): WorkOrdersPage[] {
  if (delta === 0) {
    return pages;
  }
  return pages.map((page) => shiftPageTotalCount(page, delta));
}

function isNewerTimestamp(current?: string, incoming?: string): boolean {
  if (!current || !incoming) return false;
  const difference = Date.parse(current) - Date.parse(incoming);
  if (difference !== 0) return difference > 0;
  // The API sends protobuf timestamps with up to nine fractional digits.
  const fraction = (value: string) => (value.match(/\.(\d+)/)?.[1] ?? "").padEnd(9, "0");
  return fraction(current) > fraction(incoming);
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
  if (
    data.pages.some((page) =>
      page.orders.some(({ id, updatedAt }) => id === orderId && isNewerTimestamp(updatedAt, described.updatedAt)),
    )
  ) {
    return data;
  }

  const belongs = describedOrderBelongsOnPage(described, states, query);
  const exists = orderIsOnLoadedPages(data.pages, orderId);

  if (!belongs) {
    if (!exists) {
      return data;
    }
    return {
      ...data,
      pages: shiftPagesTotalCount(
        data.pages.map((page) => {
          const orders = withoutWorkOrder(page.orders, orderId);
          if (orders === page.orders) return page;
          // A task that changed filters is still a valid server cursor.
          const cursor = orders.length === 0 ? getWorkOrdersNextPageParam(page) : undefined;
          return cursor ? { ...page, orders, emptyPageCursor: cursor } : { ...page, orders };
        }),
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
  queryClient.setQueryData<FactoriesWorkOrderSummary[]>(workOrdersListKey(organizationId, factoryId), (orders) =>
    patchCachedWorkOrderList(orders, orderId, described),
  );

  for (const query of queryClient.getQueryCache().findAll({
    queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId),
  })) {
    const pending = activeBoardFetch(query);
    if (
      pending &&
      !pending.archives.has(orderId) &&
      !isNewerTimestamp(pending.updates.get(orderId)?.updatedAt, described.updatedAt)
    ) {
      pending.updates.set(orderId, described);
    }
    queryClient.setQueryData<BoardPages>(query.queryKey, (data) =>
      replayBoardUpdates(query, data, [[orderId, described]]),
    );
  }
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
      ...(page.emptyPageCursor?.beforeId === orderId && { emptyPageCursor: undefined }),
    })),
    removed ? -1 : 0,
  );
  const pageParams = data.pageParams.slice(0, pages.length);

  while (pages.length > 1 && (pages[pages.length - 1]?.orders.length ?? 0) === 0) {
    const dropped = pages.pop();
    pageParams.pop();
    const previous = pages[pages.length - 1];
    if (!previous || !dropped) {
      break;
    }
    pages[pages.length - 1] = { ...previous, hasNextPage: dropped.hasNextPage };
  }

  return { pages, pageParams };
}

function pagedListLostNextCursor(before: InfiniteData<WorkOrdersPage>, after: InfiniteData<WorkOrdersPage>): boolean {
  const nextPageRemains = Boolean(after.pages.at(-1)?.hasNextPage);
  return (
    Boolean(getWorkOrdersNextPageParam(before.pages.at(-1))) &&
    !getWorkOrdersNextPageParam(after.pages.at(-1)) &&
    nextPageRemains
  );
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
  pending.archives.set(orderId, mayChangeCount);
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
    if (!current || (!loaded && !current.pages.some((page) => page.emptyPageCursor?.beforeId === orderId))) continue;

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
    if (pagedListLostNextCursor(current, next)) {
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
  updates: Map<string, FactoriesWorkOrder>;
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
    updates: new Map(),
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
  const nextPage = forward && pending.pageCount > 0 ? fetched.pages[pending.pageCount] : undefined;
  let data = nextPage ? { pages: [nextPage], pageParams: [fetched.pageParams.at(-1)] } : fetched;
  let count: number | undefined;
  let checked = 0;
  while (!signal.aborted && checked < pending.archives.size) {
    const mayChangeCount = [...pending.archives.values()].slice(checked).some(Boolean);
    checked = pending.archives.size;
    const firstStale = data.pages.findIndex((page) => page.orders.some(({ id }) => id && pending.archives.has(id)));
    if (firstStale >= 0) {
      ({ data, count } = await refreshArchivedPageSuffix(data, firstStale, nextPage, signal, fetchPage));
    } else if (mayChangeCount) {
      ({ data = data, count = count } = await refreshArchivedPageCount(data, Boolean(nextPage), signal, fetchPage));
    }
  }
  if (nextPage) data = appendToCurrentPages(query, data);
  data = replayBoardUpdates(query, data, pending.updates) as BoardPages;
  if (count !== undefined) {
    // The repaired server total already accounts for membership changes in stale rows.
    data = { ...data, pages: data.pages.map((page) => ({ ...page, totalCount: count })) };
  }
  pending.fetched = undefined;
  return data as T;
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
  return data;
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
