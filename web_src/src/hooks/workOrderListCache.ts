import type { FactoriesWorkOrder, FactoriesWorkOrderState, FactoriesWorkOrderSummary } from "@/api-client";
import type { InfiniteData, Query, QueryClient, QueryFunctionContext } from "@tanstack/react-query";
import {
  appendBoardPages,
  applyCountedMembership,
  archiveBoardRow,
  boardCountBasis,
  knownCountedMembership,
  markCountedMembership,
  reconciledBoardTotal,
  refreshAfterBoardArchive,
  refreshAfterBoardRepair,
  repairBoard,
  scheduleBoardCountRepair,
  type BoardFetchState,
  type BoardPages,
  type BoardRepair,
  type FetchBoardPage,
} from "./workOrderBoardRepair";
import {
  countedBoardMembership,
  observeOptimisticBoardMoves,
  removeOptimisticBoardMove,
  type OptimisticBoardMove,
} from "./workOrderBoardOptimistic";

import {
  describedOrderBelongsOnPage,
  factoryWorkOrdersPagePrefix,
  flattenWorkOrdersPages,
  getWorkOrdersNextPageParam,
  needsBoardStart,
  shiftPagesTotalCount,
  trimEmptyBoardTail,
  withBoardTotal,
  workOrdersPageQueryFromKey,
  workOrdersPageStatesFromKey,
  type WorkOrdersPage,
  type WorkOrdersPageQuery,
} from "@/pages/factories/lib/workOrderListPagination";
import {
  insertIntoLabelFilteredPages,
  newerSnapshot,
  newestPageSnapshot,
  patchCachedWorkOrderList,
  patchedWorkOrder,
  preserveNewerRows,
  preserveTaskLabels,
} from "./workOrderListSummary";

function workOrdersListKey(organizationId: string, factoryId: string) {
  return ["factories", organizationId, factoryId, "work-orders"] as const;
}

export function historicalWorkOrdersKey(organizationId: string, factoryId: string) {
  return [...workOrdersListKey(organizationId, factoryId), "including-archived"] as const;
}

function orderIsOnLoadedPages(pages: readonly WorkOrdersPage[] | undefined, orderId: string): boolean {
  return pages?.some((page) => pageContainsWorkOrder(page, orderId)) ?? false;
}

function loadedWorkOrderPagesAreComplete(pages: readonly WorkOrdersPage[]): boolean {
  const last = pages.at(-1);
  if (!last || last.hasNextPage) return false;
  const total = pages[0]?.totalCount;
  return total === undefined || total <= flattenWorkOrdersPages(pages).length;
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
  const existing = newestPageSnapshot(data.pages, orderId);
  const latest = newerSnapshot(described, existing) ?? described;
  if (latest === existing) return data;
  const belongs = describedOrderBelongsOnPage(latest, states, query);

  if (!belongs) {
    if (!existing) {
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

  if (existing) {
    return {
      ...data,
      pages: data.pages.map((page) => ({
        ...page,
        orders: page.orders.map((order) => (order.id === orderId ? patchedWorkOrder(order, latest) : order)),
      })),
    };
  }

  const [first, ...rest] = data.pages;
  const row = patchedWorkOrder({ id: latest.id ?? orderId }, latest);
  if (!first) {
    return {
      ...data,
      pages: [{ orders: [row], hasNextPage: false }],
    };
  }

  const complete = loadedWorkOrderPagesAreComplete(data.pages);
  const pages = query.labelIds?.length
    ? insertIntoLabelFilteredPages(data.pages, row, complete)
    : [{ ...first, orders: [row, ...first.orders] }, ...rest];
  if (pages === data.pages) return data;
  return {
    ...data,
    pages: shiftPagesTotalCount(pages, complete ? 1 : 0),
  };
}

export function pageKeysWithUnknownWorkOrderMembership(
  queryClient: QueryClient,
  organizationId: string,
  factoryId: string,
  orderId: string,
  described?: FactoriesWorkOrder,
): ReadonlyArray<readonly unknown[]> {
  const key = workOrdersListKey(organizationId, factoryId);
  const cached = queryClient.getQueryData<FactoriesWorkOrder | null>([...key, orderId]);
  const labelsChanged = described?.labelsRevision !== cached?.labelsRevision;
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
    const filters = workOrdersPageQueryFromKey(query.queryKey);
    // A task on an unloaded page can leave the selection when its last matching label is removed.
    if (labelsChanged) filters.labelIds = undefined;
    if (described && !describedOrderBelongsOnPage(described, workOrdersPageStatesFromKey(query.queryKey), filters)) {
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
  return syncWorkOrderListCaches(queryClient, workOrdersListKey(organizationId, factoryId), orderId, described)?.source;
}

export function applyWorkOrderToCaches(
  client: QueryClient,
  organizationId: string,
  factoryId: string,
  orderId: string,
  described: FactoriesWorkOrder,
) {
  const key = workOrdersListKey(organizationId, factoryId);
  const unknown = pageKeysWithUnknownWorkOrderMembership(client, organizationId, factoryId, orderId, described);
  const result = syncWorkOrderListCaches(client, key, orderId, described);
  if (!result) return;
  const detail = preserveTaskLabels(described, result.order);
  const update = (current?: FactoriesWorkOrder | null) => (current === null ? null : newerSnapshot(detail, current));
  client.setQueryData<FactoriesWorkOrder | null>([...key, orderId], update);
  // Mobile and direct links read by task number. Keep the popup mounted if the task leaves the board.
  if (detail.number && detail.number !== orderId) {
    client.setQueryData<FactoriesWorkOrder | null>([...key, detail.number], update);
  }
  client.setQueryData<FactoriesWorkOrderSummary[]>(historicalWorkOrdersKey(organizationId, factoryId), (orders) =>
    patchCachedWorkOrderList(orders, orderId, result.order),
  );
  for (const queryKey of unknown) void client.invalidateQueries({ queryKey });
}

function syncWorkOrderListCaches(
  queryClient: QueryClient,
  key: ReturnType<typeof workOrdersListKey>,
  orderId: string,
  described: FactoriesWorkOrder,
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
  const move = observeOptimisticBoardMoves(queryClient, organizationId, factoryId, [order])?.find(
    ({ order }) => order.id === orderId,
  );
  queryClient.setQueryData<FactoriesWorkOrderSummary[]>(key, (orders) =>
    patchCachedWorkOrderList(orders, orderId, order),
  );

  for (const query of boards) {
    patchBoardQuery(queryClient, query, orderId, { order, previous, move });
  }
  const source = order === described ? "incoming" : order === detail ? "detail" : "summary";
  return { order, source };
}

function patchBoardQuery(
  client: QueryClient,
  query: Query,
  id: string,
  update: { order: FactoriesWorkOrderSummary; previous?: FactoriesWorkOrderSummary; move?: OptimisticBoardMove },
) {
  const { order, previous, move } = update;
  const current = query.state.data as BoardPages | undefined;
  recordBoardUpdate(query, current, id, order, previous);
  const patched = replayBoardUpdates(query, current, [[id, order]]);
  const next = reconcilePatchedBoardCount(query, current, patched, id, move);
  if (!next || next === current) return;
  const unknown = next.countedUpdates?.[id] === null;
  const pending = boardFetchForWrite(query);
  if (unknown && current?.countedUpdates?.[id] !== null && pending) pending.membershipRevision++;
  client.setQueryData(query.queryKey, next);
  if (needsBoardStart(next) && !activeBoardFetch(query)) {
    void client.invalidateQueries({ queryKey: query.queryKey, exact: true }, { cancelRefetch: false });
  } else {
    void scheduleBoardCountRepair(query, () => archivesDuringFetch.get(query));
  }
}

function reconcilePatchedBoardCount(
  query: Query,
  current: BoardPages | undefined,
  next: BoardPages | undefined,
  orderId: string,
  move: OptimisticBoardMove | undefined,
): BoardPages | undefined {
  if (!current || !next) return next;
  const basis = boardCountBasis(current, query.queryHash);
  if (basis.totalCount === undefined) return next;
  const loaded = orderIsOnLoadedPages(current.pages, orderId);
  if (!move?.confirmed) {
    const included = orderIsOnLoadedPages(next.pages, orderId);
    if (loaded === included) return next;
    // An inserted row on a partial board may already be in the total.
    const counted = knownCountedMembership(basis, orderId);
    if (counted === null) return withBoardTotal(next, basis.totalCount);
    if (counted !== undefined) return applyCountedMembership(next, orderId, basis.totalCount, counted, included);
    return markCountedMembership(next, orderId, next.pages[0]?.totalCount === basis.totalCount ? null : included);
  }
  const states = workOrdersPageStatesFromKey(query.queryKey);
  const filters = workOrdersPageQueryFromKey(query.queryKey);
  const included = describedOrderBelongsOnPage(move.confirmed, states, filters);
  const counted = countedBoardMembership(move, basis, {
    included,
    initiallyIncluded: describedOrderBelongsOnPage(move.previous, states, filters),
    loaded,
    hasUnloadedRows: !loadedWorkOrderPagesAreComplete(current.pages),
  });
  if (counted === included && next === current) return next;
  return applyCountedMembership(next, orderId, basis.totalCount, counted, included);
}

function newestBoardSnapshot(boards: Query[], orderId: string, newest: FactoriesWorkOrderSummary | undefined) {
  for (const query of boards) {
    newest = newerSnapshot(newest, activeBoardFetch(query)?.updates.get(orderId));
    const pages = (query.state.data as BoardPages | undefined)?.pages;
    newest = newerSnapshot(newest, newestPageSnapshot(pages, orderId));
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
  const pending = boardFetchForWrite(query);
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

type ArchiveContext = { order: FactoriesWorkOrder; unknownMembershipKeys: ReadonlyArray<readonly unknown[]> };

function recordArchive(query: Query, orderId: string, loaded: boolean, context?: ArchiveContext) {
  const pending = boardFetchForWrite(query);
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
    if (mayChangeCount) pending.membershipRevision++;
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
  removeOptimisticBoardMove(queryClient, organizationId, factoryId, orderId);
  queryClient.setQueryData<FactoriesWorkOrderSummary[]>(workOrdersListKey(organizationId, factoryId), (orders) => {
    if (!orders) {
      return orders;
    }
    return withoutWorkOrder(orders, orderId);
  });

  for (const query of queryClient.getQueryCache().findAll({
    queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId),
  })) {
    const current = queryClient.getQueryData<BoardPages>(query.queryKey);
    const loaded = orderIsOnLoadedPages(current?.pages, orderId);
    recordArchive(query, orderId, loaded, archiveContext);
    if (!current || !loaded) continue;

    const next = archiveBoardRow(query, current, orderId);
    const before = getWorkOrdersNextPageParam(current.pages.at(-1));
    const after = getWorkOrdersNextPageParam(next.pages.at(-1));
    const interrupted =
      query.state.fetchStatus !== "idle" &&
      query.state.fetchMeta?.fetchMore?.direction === "forward" &&
      (!after || before?.beforeId !== after.beforeId);
    if (interrupted) {
      // Reverting the fetch would also revert websocket writes made since it started.
      void query.cancel({ silent: true });
      query.setState({ fetchStatus: "idle" });
    }
    // A manual success clears TanStack's pre-fetch rollback snapshot while
    // keeping the fetch active. Leaving the board must not restore this task.
    queryClient.setQueryData(query.queryKey, next);
    void refreshAfterBoardArchive(queryClient, query, next, interrupted, () => archivesDuringFetch.get(query));
  }
}

const archivesDuringFetch = new WeakMap<Query, BoardFetchState>();

function activeBoardFetch(query: Query) {
  if (query.state.fetchStatus !== "idle") return boardFetchForWrite(query);
}

function boardFetchForWrite(query: Query) {
  const pending = archivesDuringFetch.get(query);
  if (pending?.checkingCount || (pending && !pending.signal.aborted && query.state.fetchStatus !== "idle")) {
    return pending;
  }
}

function archiveFetchState(
  query: Query,
  { client, signal }: Pick<QueryFunctionContext, "client" | "signal">,
  fetchPage: FetchBoardPage,
) {
  const previous = archivesDuringFetch.get(query);
  if (previous?.signal === signal) return previous;
  const data = query.state.data as BoardPages | undefined;
  const pending: BoardFetchState = {
    cache: client.getQueryCache(),
    promise: query.promise,
    signal,
    fetchPage,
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
  context: Pick<QueryFunctionContext, "client" | "signal">,
  fetchPage: FetchBoardPage,
  observeRows?: (orders: Iterable<FactoriesWorkOrderSummary>) => void,
): Promise<T> {
  const pending = archiveFetchState(query, context, fetchPage);
  const forward = query.state.fetchMeta?.fetchMore?.direction === "forward";
  const fetched = (pending.fetched ??= (await fetch()) as BoardPages);
  const nextPage = forward && pending.pageCount > 0 ? fetched.pages[pending.pageCount] : undefined;
  let repair: BoardRepair = {
    data: nextPage ? { pages: [nextPage], pageParams: [fetched.pageParams.at(-1)] } : fetched,
    isCursorPage: Boolean(nextPage),
    checked: 0,
    countRevision: 0,
  };
  let restarted = false;
  while (!pending.signal.aborted) {
    const outstanding = repairBoard(repair, pending, fetchPage);
    if (outstanding) {
      repair = await outstanding;
      continue;
    }
    const fresh = preserveNewerRows(repair.data, query.state.data as BoardPages | undefined);
    const data = repair.isCursorPage ? appendBoardPages(query, fresh) : fresh;
    const replayed = replayBoardUpdates(query, data, pending.updates)!;
    if (restarted || !needsBoardStart(replayed)) {
      refreshAfterBoardRepair(query, repair, pending, replayed, () => archivesDuringFetch.get(query));
      pending.fetched = undefined;
      observeRows?.(replayed.pages.flatMap((page) => page.orders));
      return reconciledBoardTotal(query, replayed, repair, pending) as T;
    }
    // Restart when no retained page can supply a cursor.
    restarted = true;
    const countRevision = pending.membershipRevision;
    const first = await fetchPage(undefined, pending.signal);
    const dataFromStart = { pages: [first], pageParams: [undefined] };
    repair = { ...repair, data: dataFromStart, isCursorPage: false, countPage: first, countRevision };
  }
  return fetched as T;
}

function replayBoardUpdates(
  query: Query,
  data: BoardPages | undefined,
  updates: Iterable<[string, FactoriesWorkOrderSummary]>,
): BoardPages | undefined {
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
  return newestBoardSnapshot(
    queryClient.getQueryCache().findAll({
      queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId),
    }),
    orderId,
    fromList,
  );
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
