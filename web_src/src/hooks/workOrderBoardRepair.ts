import type { FactoriesWorkOrderSummary } from "@/api-client";
import type { InfiniteData, Query, QueryCache, QueryClient } from "@tanstack/react-query";
import {
  describedOrderBelongsOnPage,
  flattenWorkOrdersPages,
  getWorkOrdersNextPageParam,
  needsBoardStart,
  trimEmptyBoardTail,
  withBoardTotal,
  workOrdersPageQueryFromKey,
  workOrdersPageStatesFromKey,
  type WorkOrdersPage,
  type WorkOrdersPageCursor,
} from "@/pages/factories/lib/workOrderListPagination";
import { hasNewerTaskLabels, isNewerTimestamp } from "./workOrderListSummary";

export type BoardPages = InfiniteData<WorkOrdersPage, WorkOrdersPageCursor | undefined> & {
  countStale?: boolean;
  countVersion?: number;
  countFinishedVersion?: number;
  countedRows?: string[];
  countedAllRows?: boolean;
  countedUpdates?: Record<string, boolean | null>;
};
export type FetchBoardPage = (
  cursor: WorkOrdersPageCursor | undefined,
  signal: AbortSignal,
  limit?: number,
) => Promise<WorkOrdersPage>;
export type BoardFetchState = {
  cache: QueryCache;
  promise: Promise<unknown> | undefined;
  signal: AbortSignal;
  fetchPage: FetchBoardPage;
  archives: Map<string, boolean>;
  archiveChecks: boolean[];
  updates: Map<string, FactoriesWorkOrderSummary>;
  membershipRevision: number;
  fetched?: BoardPages;
  pageCount: number;
  checkingCount?: boolean;
};
export type BoardRepair = {
  data: BoardPages;
  isCursorPage: boolean;
  checked: number;
  countRevision: number;
  countPage?: WorkOrdersPage;
  recounted?: boolean;
  recountFailed?: boolean;
};

const boardCursorRecovery = { fetchMore: undefined };
const maxImmediateCountRequests = 2;
const maxBoardCountFailures = 3;
const boardCountQuietPeriodMs = 300;
let countVersion = 0;

// Order count requests and dispatch confirmations without comparing client and server clocks.
export function nextBoardCountVersion(): number {
  return ++countVersion;
}

export function boardCountBasis(data: BoardPages | undefined, queryHash: string) {
  return {
    queryHash,
    totalCount: data?.pages[0]?.totalCount,
    hasMore: data?.pages.at(-1)?.hasNextPage,
    version: data?.countVersion ?? 0,
    finishedVersion: data?.countFinishedVersion,
    countedRows: data?.countedRows,
    countedAllRows: data?.countedAllRows,
    countedUpdates: data?.countedUpdates,
    countStale: data?.countStale,
  };
}

export function knownCountedMembership(
  {
    countedUpdates,
    countedRows,
    countedAllRows,
  }: Pick<BoardPages, "countedUpdates" | "countedRows" | "countedAllRows">,
  id?: string,
) {
  if (id && countedUpdates && Object.prototype.hasOwnProperty.call(countedUpdates, id)) return countedUpdates[id];
  if (id && countedRows?.includes(id)) return true;
  if (countedAllRows) return false;
}

export function markCountedMembership(data: BoardPages, id: string, included: boolean | null): BoardPages {
  return { ...data, countedUpdates: { ...data.countedUpdates, [id]: included } };
}

export function applyCountedMembership(
  data: BoardPages,
  id: string,
  total: number,
  counted: boolean | undefined,
  included: boolean,
) {
  const adjusted = Math.max(0, total + Number(included) - Number(counted ?? included));
  return markCountedMembership(withBoardTotal(data, adjusted), id, counted === undefined ? null : included);
}

export function withFreshBoardCount(data: BoardPages, page: WorkOrdersPage, countedAllRows = false): BoardPages {
  if (page.totalCount === undefined) return data;
  return {
    ...withBoardTotal(data, page.totalCount),
    countStale: undefined,
    countVersion: page.countVersion,
    countFinishedVersion: page.countFinishedVersion,
    countedRows: page.orders.flatMap(({ id }) => (id ? [id] : [])),
    countedAllRows,
    countedUpdates: undefined,
  };
}

export function reconciledBoardTotal(query: Query, data: BoardPages, repair: BoardRepair, pending: BoardFetchState) {
  const countPage = boardRepairCountPage(repair);
  if (shouldHideBoardCount(query, repair, pending)) return { ...data, countStale: true };
  if (countPage?.totalCount === undefined) return data;
  if (isCompleteBoardFetch(repair)) {
    const orders = flattenWorkOrdersPages(data.pages);
    return withFreshBoardCount(data, { ...countPage, orders, totalCount: orders.length }, true);
  }

  const counted = withFreshBoardCount(data, countPage, countPage.totalCount === countPage.orders.length);
  const states = workOrdersPageStatesFromKey(query.queryKey);
  const filters = workOrdersPageQueryFromKey(query.queryKey);
  const rows = new Set(flattenWorkOrdersPages(data.pages).map(({ id }) => id));
  const removed = new Set<string>();
  // A row in the same snapshot as the total was counted, even if replay removes it.
  for (const row of countPage.orders) {
    const { id, updatedAt } = row;
    const update = id && pending.updates.get(id);
    if (!id || !update || rows.has(id)) continue;
    if (!isNewerTimestamp(update.updatedAt, updatedAt) && !hasNewerTaskLabels(update, row)) continue;
    if (describedOrderBelongsOnPage(update, states, filters)) continue;
    removed.add(id);
  }
  if (removed.size === 0) return counted;
  return {
    ...withBoardTotal(counted, Math.max(0, countPage.totalCount - removed.size)),
    countedUpdates: Object.fromEntries(Array.from(removed, (id) => [id, false])),
  };
}

function boardRepairCountPage(repair: BoardRepair) {
  return [repair.countPage, repair.data.pages.at(-1), repair.data.pages[0]].find(
    (page) => page?.totalCount !== undefined,
  );
}

export function boardCountIsUnknown(basis?: Pick<BoardPages, "countStale" | "countedUpdates">) {
  return basis?.countStale || Object.values(basis?.countedUpdates ?? {}).includes(null);
}

function hasUnknownBoardCount(query: Query) {
  return boardCountIsUnknown(query.state.data as BoardPages | undefined);
}

function shouldHideBoardCount(query: Query, repair: BoardRepair, pending: BoardFetchState) {
  if (!boardRepairCountPage(repair)) return hasUnknownBoardCount(query);
  return boardCountNeedsRepair(repair, pending) && (repair.recountFailed || hasUnknownBoardCount(query));
}

function boardCountNeedsRepair(repair: BoardRepair, pending: BoardFetchState) {
  return !isCompleteBoardFetch(repair) && repair.countRevision !== pending.membershipRevision;
}

export function archiveBoardRow(query: Query, data: BoardPages, id: string): BoardPages {
  const pages = data.pages.map((page) => ({ ...page, orders: page.orders.filter((order) => order.id !== id) }));
  const next = trimEmptyBoardTail({ ...data, pages });
  const basis = boardCountBasis(data, query.queryHash);
  if (basis.totalCount === undefined) return next;
  const counted = knownCountedMembership(basis, id);
  return applyCountedMembership(next, id, basis.totalCount, counted === null ? undefined : (counted ?? true), false);
}

export async function refreshAfterBoardArchive(
  client: QueryClient,
  query: Query,
  data: BoardPages,
  interrupted: boolean,
  pending: () => BoardFetchState | undefined,
) {
  if (needsBoardStart(data)) {
    void client.invalidateQueries({ queryKey: query.queryKey, exact: true }, { cancelRefetch: false });
  }
  if (interrupted) await resumeArchivePagination(query);
  await scheduleBoardCountRepair(query, pending);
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

export function appendBoardPages(query: Query, data: BoardPages): BoardPages {
  // The next-page request captured the loaded pages before intervening writes.
  const current = query.state.data as BoardPages;
  return {
    ...current,
    pages: [...current.pages, ...data.pages],
    pageParams: [...current.pageParams, ...data.pageParams],
  };
}

export function refreshAfterBoardRepair(
  query: Query,
  repair: BoardRepair,
  pending: BoardFetchState,
  replayed: BoardPages,
  currentFetch: () => BoardFetchState | undefined,
) {
  const countPage = boardRepairCountPage(repair);
  const staleCount = countPage ? boardCountNeedsRepair(repair, pending) : hasUnknownBoardCount(query);
  const recoverCursor =
    needsBoardStart(replayed) &&
    query.state.fetchMeta !== boardCursorRecovery &&
    getWorkOrdersNextPageParam(repair.data.pages.at(-1));
  if (!recoverCursor) {
    if (staleCount) void scheduleBoardCountRepair(query, currentFetch, pending.promise);
    return;
  }

  // Wait for the repaired pages to commit before starting a separate fetch.
  const completedFetch = pending.promise;
  void completedFetch
    ?.then(async () => {
      const state = query.state;
      const data = state.data as BoardPages | undefined;
      if (
        query.isActive() &&
        query.promise === completedFetch &&
        state.fetchStatus === "idle" &&
        data &&
        needsBoardStart(data)
      ) {
        await query.fetch(undefined, { meta: boardCursorRecovery }).catch(() => undefined);
      }
      if (staleCount) await scheduleBoardCountRepair(query, currentFetch, completedFetch);
    })
    .catch(() => undefined);
}

export async function scheduleBoardCountRepair(
  query: Query,
  currentFetch: () => BoardFetchState | undefined,
  requiredFor?: Promise<unknown>,
) {
  let completed = query.promise;
  while (completed && query.isActive() && (requiredFor || hasUnknownBoardCount(query))) {
    const succeeded = await completed.then(
      () => true,
      () => false,
    );
    // A successful replacement can supply its own count. A failed one cannot.
    if (succeeded && completed !== requiredFor) requiredFor = undefined;
    const pending = currentFetch();
    if (query.promise === completed && pending?.promise === completed && (requiredFor || hasUnknownBoardCount(query))) {
      await updateBoardCount(query, completed, pending);
    }
    // A failed replacement fetch can leave the same total hidden.
    if (query.promise === completed) return;
    completed = query.promise;
  }
}

async function updateBoardCount(query: Query, completedFetch: Promise<unknown>, pending: BoardFetchState) {
  // A canceled page can still leave an ambiguous count when there is no cursor to resume.
  const controller = new AbortController();
  const { signal } = controller;
  const canRepair = () =>
    !signal.aborted && query.isActive() && query.promise === completedFetch && query.state.fetchStatus === "idle";
  if (pending.checkingCount || !canRepair()) return;
  const unsubscribe = pending.cache.subscribe((event) => {
    if (event.query !== query) return;
    // The fetch event fires before TanStack replaces the promise.
    if (event.type === "removed" || (event.type === "updated" && event.action.type === "fetch") || !query.isActive()) {
      controller.abort();
    }
  });
  pending.checkingCount = true;
  try {
    await fetchFreshBoardCount(pending, signal, canRepair, (page) => {
      const data = query.state.data as BoardPages | undefined;
      // Only update data. A count response cannot clear a page fetch error.
      if (data) query.setState({ data: withFreshBoardCount(data, page, !page.hasNextPage) });
    });
  } finally {
    unsubscribe();
    pending.checkingCount = false;
  }
}

async function fetchFreshBoardCount(
  pending: BoardFetchState,
  signal: AbortSignal,
  canRepair: () => boolean,
  commit: (page: WorkOrdersPage) => void,
) {
  let failures = 0;
  let superseded = 0;
  while (failures < maxBoardCountFailures && canRepair()) {
    if (failures) {
      await new Promise<void>((resolve) => setTimeout(resolve, boardCountQuietPeriodMs * 2 ** (failures - 1)));
    } else if (superseded >= maxImmediateCountRequests) {
      await waitForBoardCountQuiet(pending, canRepair);
    }
    if (!canRepair()) return;
    const revision = pending.membershipRevision;
    const page = await pending.fetchPage(undefined, signal, 1).catch(() => undefined);
    if (!canRepair()) return;
    if (page?.totalCount === undefined) {
      failures++;
      continue;
    }
    if (revision === pending.membershipRevision) return commit(page);
    failures = 0;
    superseded++;
  }
}

async function waitForBoardCountQuiet(pending: BoardFetchState, canRepair: () => boolean) {
  while (canRepair()) {
    const revision = pending.membershipRevision;
    await new Promise<void>((resolve) => setTimeout(resolve, boardCountQuietPeriodMs));
    if (revision === pending.membershipRevision) return;
  }
}

export function repairBoard(
  repair: BoardRepair,
  pending: BoardFetchState,
  fetchPage: FetchBoardPage,
): Promise<BoardRepair> | undefined {
  if (repair.checked < pending.archiveChecks.length) return repairArchivedRows(repair, pending, fetchPage);
  const countRevision = pending.membershipRevision;
  if (repair.recounted || !boardCountNeedsRepair(repair, pending) || !boardRepairCountPage(repair)) return;
  // Recount once so membership changes cannot keep this fetch pending.
  return fetchPage(undefined, pending.signal, 1)
    .catch(() => undefined)
    .then((countPage) => ({
      ...repair,
      ...(countPage?.totalCount !== undefined && { countRevision, countPage }),
      recounted: true,
      recountFailed: countPage?.totalCount === undefined,
    }));
}

async function repairArchivedRows(
  repair: BoardRepair,
  pending: BoardFetchState,
  fetchPage: FetchBoardPage,
): Promise<BoardRepair> {
  const { data } = repair;
  const checked = pending.archiveChecks.length;
  const countRevision = pending.membershipRevision;
  const stale = data.pages.findIndex((page) => page.orders.some(({ id }) => id && pending.archives.has(id)));
  const mayChangeCount = pending.archiveChecks.slice(repair.checked).some(Boolean);
  const result =
    stale >= 0
      ? await refreshArchivedPageSuffix(data, stale, repair.isCursorPage, pending.signal, fetchPage)
      : mayChangeCount && !isCompleteBoardFetch(repair)
        ? await refreshArchivedPageCount(data, pending.signal, fetchPage)
        : {};
  return {
    ...repair,
    ...result,
    checked,
    countRevision: result.countPage?.totalCount === undefined ? repair.countRevision : countRevision,
  };
}

async function refreshArchivedPageSuffix(
  data: BoardPages,
  firstStale: number,
  isCursorPage: boolean,
  signal: AbortSignal,
  fetchPage: FetchBoardPage,
) {
  const pages = data.pages.slice(0, firstStale);
  const pageParams = data.pageParams.slice(0, firstStale);
  let countPage: WorkOrdersPage | undefined;
  for (let i = firstStale; i < data.pages.length && !signal.aborted; i++) {
    const cursor = isCursorPage ? data.pageParams[0] : getWorkOrdersNextPageParam(pages.at(-1));
    if (i > 0 && !cursor) break;
    const page = await fetchPage(cursor, signal);
    countPage = page;
    pages.push(page);
    pageParams.push(cursor);
  }
  return { data: { pages, pageParams }, countPage };
}

async function refreshArchivedPageCount(data: BoardPages, signal: AbortSignal, fetchPage: FetchBoardPage) {
  if (data.pages[0]?.totalCount === undefined) return {};
  // An unloaded archived task can affect the total even when no row is stale.
  const countPage = await fetchPage(undefined, signal, 1).catch(() => undefined);
  // Let usable rows commit and retry after the fetch settles.
  return countPage?.totalCount === undefined ? { recounted: true, recountFailed: true } : { countPage };
}

function isCompleteBoardFetch({ data, isCursorPage }: BoardRepair): boolean {
  // Only a single response with no cursor can prove that all matching rows were loaded.
  return (
    !isCursorPage && data.pages.length === 1 && data.pages[0]?.hasNextPage === false && data.pageParams[0] === undefined
  );
}
