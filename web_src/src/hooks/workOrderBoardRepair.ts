import type { FactoriesWorkOrderSummary } from "@/api-client";
import type { InfiniteData, Query } from "@tanstack/react-query";
import {
  getWorkOrdersNextPageParam,
  needsBoardStart,
  withBoardTotal,
  type WorkOrdersPage,
  type WorkOrdersPageCursor,
} from "@/pages/factories/lib/workOrderListPagination";

export type BoardPages = InfiniteData<WorkOrdersPage, WorkOrdersPageCursor | undefined> & {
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
  signal: AbortSignal;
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
  checked: number;
  countRevision: number;
  countPage?: WorkOrdersPage;
  recounted?: boolean;
};

const boardCursorRecovery = { fetchMore: undefined };
const maxImmediateCountRequests = 2;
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
  };
}

export function withFreshBoardCount(data: BoardPages, page: WorkOrdersPage, countedAllRows = false): BoardPages {
  if (page.totalCount === undefined) return data;
  return {
    ...withBoardTotal(data, page.totalCount),
    countVersion: page.countVersion,
    countFinishedVersion: page.countFinishedVersion,
    countedRows: page.orders.flatMap(({ id }) => (id ? [id] : [])),
    countedAllRows,
    countedUpdates: undefined,
  };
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
  fetchPage: FetchBoardPage,
) {
  const staleCount =
    !isCompleteBoardFetch(repair.data) &&
    repair.countPage?.totalCount !== undefined &&
    repair.countRevision !== pending.membershipRevision;
  const recoverCursor =
    needsBoardStart(replayed) &&
    query.state.fetchMeta !== boardCursorRecovery &&
    getWorkOrdersNextPageParam(repair.data.pages.at(-1));
  if (!staleCount && !recoverCursor) return;

  // Wait for the repaired pages to commit before starting a separate fetch.
  const completedFetch = query.promise;
  void completedFetch
    ?.then(async () => {
      const state = query.state;
      const data = state.data as BoardPages | undefined;
      if (!query.isActive() || query.promise !== completedFetch || state.fetchStatus !== "idle" || !data) return;
      if (recoverCursor && needsBoardStart(data)) {
        await query.fetch(undefined, { meta: boardCursorRecovery });
      } else if (staleCount) {
        await updateBoardCount(query, completedFetch, pending, fetchPage);
      }
    })
    .catch(() => undefined);
}

async function updateBoardCount(
  query: Query,
  completedFetch: Promise<unknown>,
  pending: BoardFetchState,
  fetchPage: FetchBoardPage,
) {
  pending.checkingCount = true;
  try {
    let attempts = 0;
    while (canRepairBoardCount(query, completedFetch, pending)) {
      if (attempts++ >= maxImmediateCountRequests && !(await waitForBoardCountQuiet(query, completedFetch, pending))) {
        return;
      }
      const revision = pending.membershipRevision;
      const page = await fetchPage(undefined, pending.signal, 1);
      if (!canRepairBoardCount(query, completedFetch, pending)) return;
      // Coalesce writes during the request into one new count-only request.
      if (revision !== pending.membershipRevision) continue;
      const data = query.state.data as BoardPages | undefined;
      if (data && page.totalCount !== undefined) query.setData(withFreshBoardCount(data, page), { manual: true });
      return;
    }
  } finally {
    pending.checkingCount = false;
  }
}

async function waitForBoardCountQuiet(query: Query, completedFetch: Promise<unknown>, pending: BoardFetchState) {
  while (canRepairBoardCount(query, completedFetch, pending)) {
    const revision = pending.membershipRevision;
    await new Promise<void>((resolve) => setTimeout(resolve, boardCountQuietPeriodMs));
    if (revision === pending.membershipRevision) return canRepairBoardCount(query, completedFetch, pending);
  }
  return false;
}

function canRepairBoardCount(query: Query, completedFetch: Promise<unknown>, pending: BoardFetchState) {
  return (
    !pending.signal.aborted &&
    query.isActive() &&
    query.promise === completedFetch &&
    query.state.fetchStatus === "idle"
  );
}

export function repairBoard(
  repair: BoardRepair,
  pending: BoardFetchState,
  nextPage: WorkOrdersPage | undefined,
  fetchPage: FetchBoardPage,
): Promise<BoardRepair> | undefined {
  if (repair.checked < pending.archiveChecks.length) return repairArchivedRows(repair, pending, nextPage, fetchPage);
  const countRevision = pending.membershipRevision;
  if (isCompleteBoardFetch(repair.data) || repair.recounted || repair.countRevision === countRevision) return;
  if (repair.countPage?.totalCount === undefined && !repair.data.pages.some((page) => page.totalCount !== undefined))
    return;
  // Recount once so membership changes cannot keep this fetch pending.
  return fetchPage(undefined, pending.signal, 1).then((countPage) => ({
    ...repair,
    countRevision,
    countPage,
    recounted: true,
  }));
}

async function repairArchivedRows(
  repair: BoardRepair,
  pending: BoardFetchState,
  nextPage: WorkOrdersPage | undefined,
  fetchPage: FetchBoardPage,
): Promise<BoardRepair> {
  const { data } = repair;
  const checked = pending.archiveChecks.length;
  const countRevision = pending.membershipRevision;
  const stale = data.pages.findIndex((page) => page.orders.some(({ id }) => id && pending.archives.has(id)));
  const mayChangeCount = pending.archiveChecks.slice(repair.checked).some(Boolean);
  const result =
    stale >= 0
      ? await refreshArchivedPageSuffix(data, stale, nextPage, pending.signal, fetchPage)
      : mayChangeCount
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
  nextPage: WorkOrdersPage | undefined,
  signal: AbortSignal,
  fetchPage: FetchBoardPage,
) {
  const pages = data.pages.slice(0, firstStale);
  const pageParams = data.pageParams.slice(0, firstStale);
  let countPage: WorkOrdersPage | undefined;
  for (let i = firstStale; i < data.pages.length && !signal.aborted; i++) {
    const cursor = nextPage ? data.pageParams[0] : getWorkOrdersNextPageParam(pages.at(-1));
    if (i > 0 && !cursor) break;
    const page = await fetchPage(cursor, signal);
    countPage = page;
    pages.push(page);
    pageParams.push(cursor);
  }
  return { data: { pages, pageParams }, countPage };
}

async function refreshArchivedPageCount(data: BoardPages, signal: AbortSignal, fetchPage: FetchBoardPage) {
  if (data.pages[0]?.totalCount === undefined || isCompleteBoardFetch(data)) return {};
  // An unloaded archived task can affect the total even when no row is stale.
  return { countPage: await fetchPage(undefined, signal, 1) };
}

export function isCompleteBoardFetch(data: BoardPages): boolean {
  // Only a single response with no cursor can prove that all matching rows were loaded.
  return data.pages.length === 1 && data.pages[0]?.hasNextPage === false && data.pageParams[0] === undefined;
}
