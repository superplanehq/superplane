import type { FactoriesWorkOrderSummary } from "@/api-client";
import type { InfiniteData, Query } from "@tanstack/react-query";
import {
  getWorkOrdersNextPageParam,
  needsBoardStart,
  withBoardTotal,
  type WorkOrdersPage,
  type WorkOrdersPageCursor,
} from "@/pages/factories/lib/workOrderListPagination";

export type BoardPages = InfiniteData<WorkOrdersPage, WorkOrdersPageCursor | undefined>;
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
  count?: number;
  recounted?: boolean;
};

const boardCursorRecovery = { fetchMore: undefined };

export function appendBoardPages(query: Query, data: BoardPages): BoardPages {
  // The next-page request captured the loaded pages before intervening writes.
  const current = query.state.data as BoardPages;
  return { pages: [...current.pages, ...data.pages], pageParams: [...current.pageParams, ...data.pageParams] };
}

export function refreshAfterBoardRepair(
  query: Query,
  repair: BoardRepair,
  pending: BoardFetchState,
  lostCursor: boolean,
  fetchPage: FetchBoardPage,
) {
  const staleCount = repair.count !== undefined && repair.countRevision !== pending.membershipRevision;
  const recoverCursor =
    lostCursor && query.state.fetchMeta !== boardCursorRecovery && getWorkOrdersNextPageParam(repair.data.pages.at(-1));
  if (!staleCount && !recoverCursor) return;

  // Wait for the repaired pages to commit before starting a separate fetch.
  void query.promise
    ?.then(async () => {
      const state = query.state;
      const data = state.data as BoardPages | undefined;
      if (!query.isActive() || state.fetchStatus !== "idle" || !data) return;
      if (recoverCursor && needsBoardStart(data)) {
        await query.fetch(undefined, { meta: boardCursorRecovery });
      } else if (staleCount) {
        await updateBoardCount(query, data, pending, fetchPage);
      }
    })
    .catch(() => undefined);
}

async function updateBoardCount(query: Query, data: BoardPages, pending: BoardFetchState, fetchPage: FetchBoardPage) {
  const state = query.state;
  const revision = pending.membershipRevision;
  const checked = pending.archiveChecks.length;
  pending.checkingCount = true;
  try {
    const { totalCount } = await fetchPage(undefined, pending.signal, 1);
    if (
      query.isActive() &&
      query.state === state &&
      revision === pending.membershipRevision &&
      checked === pending.archiveChecks.length &&
      totalCount !== undefined
    ) {
      query.setData(withBoardTotal(data, totalCount), { manual: true });
    }
  } finally {
    pending.checkingCount = false;
  }
}

export function repairBoard(
  repair: BoardRepair,
  pending: BoardFetchState,
  nextPage: WorkOrdersPage | undefined,
  fetchPage: FetchBoardPage,
): Promise<BoardRepair> | undefined {
  if (repair.checked < pending.archiveChecks.length) return repairArchivedRows(repair, pending, nextPage, fetchPage);
  const countRevision = pending.membershipRevision;
  if (repair.recounted || repair.countRevision === countRevision) return;
  if (repair.count === undefined && !repair.data.pages.some((page) => page.totalCount !== undefined)) return;
  // Recount once so membership changes cannot keep this fetch pending.
  return fetchPage(undefined, pending.signal, 1).then(({ totalCount }) => ({
    ...repair,
    countRevision,
    count: totalCount,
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
        ? await refreshArchivedPageCount(data, Boolean(nextPage), pending.signal, fetchPage)
        : {};
  return {
    ...repair,
    ...result,
    checked,
    countRevision: result.count === undefined ? repair.countRevision : countRevision,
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
