import type {
  FactoriesListWorkOrdersResponse,
  FactoriesWorkOrderResult,
  FactoriesWorkOrderState,
  FactoriesWorkOrderSummary,
} from "@/api-client";
import type { InfiniteData } from "@tanstack/react-query";

import { belongsToLineBoard } from "./linePhaseRuns";
import type { WorkOrderDisplayStatus } from "./workOrderProgress";

export const BOARD_BACKLOG_PAGE_SIZE = 20;
export const BOARD_OPEN_PAGE_SIZE = 50;
export const BOARD_DONE_PAGE_SIZE = 20;
export const WORK_ORDER_LIST_PAGE_SIZE = 100;

export const BOARD_BACKLOG_STATES = ["STATE_DRAFT"] as const satisfies readonly FactoriesWorkOrderState[];
export const BOARD_OPEN_STATES = ["STATE_OPEN"] as const satisfies readonly FactoriesWorkOrderState[];
export const BOARD_DONE_STATES = ["STATE_CLOSED"] as const satisfies readonly FactoriesWorkOrderState[];
export const BOARD_DONE_RESULTS = [
  "RESULT_COMPLETED",
  "RESULT_FAILED",
  "RESULT_REJECTED",
  "RESULT_PR_CLOSED",
] as const satisfies readonly FactoriesWorkOrderResult[];

/** Done-page results. A single selected status narrows the page to that result. */
export function boardDoneResultsForStatuses(
  statuses: readonly WorkOrderDisplayStatus[],
): readonly FactoriesWorkOrderResult[] {
  const results = statuses.flatMap((status) => {
    if (status === "completed") return ["RESULT_COMPLETED"] as const;
    if (status === "failed") return ["RESULT_FAILED"] as const;
    if (status === "rejected") return ["RESULT_REJECTED", "RESULT_PR_CLOSED"] as const;
    return [];
  });
  if (results.length === 0) {
    return BOARD_DONE_RESULTS;
  }
  return results;
}

export type WorkOrdersPageCursor = {
  beforeId: string;
};

export type WorkOrdersPage = {
  orders: FactoriesWorkOrderSummary[];
  hasNextPage: boolean;
  totalCount?: number;
  countVersion?: number;
  countFinishedVersion?: number;
};

export function uniqueWorkOrdersById<T extends { id?: string }>(orders: T[]): T[] {
  const seen = new Set<string>();
  const unique: T[] = [];
  for (const order of orders) {
    const id = order.id;
    if (id) {
      if (seen.has(id)) {
        continue;
      }
      seen.add(id);
    }
    unique.push(order);
  }
  return unique;
}

export function flattenWorkOrdersPages(
  pages: readonly (WorkOrdersPage | undefined)[] | undefined,
): FactoriesWorkOrderSummary[] {
  return uniqueWorkOrdersById(pages?.flatMap((page) => page?.orders ?? []) ?? []);
}

export function getWorkOrdersNextPageParam(lastPage: WorkOrdersPage | undefined): WorkOrdersPageCursor | undefined {
  if (!lastPage?.hasNextPage) {
    return undefined;
  }
  const last = lastPage.orders.at(-1);
  return last?.id ? { beforeId: last.id } : undefined;
}

export function trimEmptyBoardTail<T extends InfiniteData<WorkOrdersPage>>(data: T): T {
  const { pages, pageParams } = data;
  const last = pages.at(-1);
  if (!last || last.orders.length > 0 || pages.length < 2) return data;
  let retainedCount = pages.length - 1;
  while (retainedCount > 1 && pages[retainedCount - 1]!.orders.length === 0) {
    retainedCount--;
  }
  const retained = pages.slice(0, retainedCount);
  retained[retained.length - 1] = { ...retained[retained.length - 1]!, hasNextPage: last.hasNextPage };
  return { ...data, pages: retained, pageParams: pageParams.slice(0, retained.length) };
}

export function needsBoardStart(data: InfiniteData<WorkOrdersPage>): boolean {
  const last = data.pages.at(-1);
  return Boolean(last?.hasNextPage && !getWorkOrdersNextPageParam(last));
}

export function withBoardTotal<T>(data: InfiniteData<WorkOrdersPage, T>, totalCount?: number) {
  return totalCount === undefined ? data : { ...data, pages: data.pages.map((page) => ({ ...page, totalCount })) };
}

export function shiftPagesTotalCount(pages: WorkOrdersPage[], delta: number): WorkOrdersPage[] {
  if (delta === 0) return pages;
  return pages.map((page) =>
    page.totalCount === undefined ? page : { ...page, totalCount: Math.max(0, page.totalCount + delta) },
  );
}

export function workOrdersPageFromResponse(response: FactoriesListWorkOrdersResponse | undefined): WorkOrdersPage {
  return {
    orders: response?.orders ?? [],
    hasNextPage: Boolean(response?.hasNextPage),
    totalCount: response?.totalCount,
  };
}

export function factoryWorkOrdersPagePrefix(organizationId: string, factoryId: string) {
  return ["factories", organizationId, factoryId, "work-orders-page"] as const;
}

/** Server-side filters for one board /orders page query. */
export type WorkOrdersPageQuery = {
  userId?: string;
  unassigned: boolean;
  results: readonly FactoriesWorkOrderResult[];
  lineId?: string;
  labelIds?: readonly string[];
};

export function normalizeWorkOrdersPageQuery(query?: Partial<WorkOrdersPageQuery>): WorkOrdersPageQuery {
  return {
    userId: query?.userId,
    unassigned: Boolean(query?.unassigned),
    results: [...(query?.results ?? [])].sort(),
    lineId: query?.lineId,
    ...(query?.labelIds?.length ? { labelIds: [...new Set(query.labelIds)].sort() } : {}),
  };
}

export function factoryWorkOrdersPageKey(
  organizationId: string,
  factoryId: string,
  states: readonly FactoriesWorkOrderState[],
  query?: Partial<WorkOrdersPageQuery>,
) {
  const normalized = normalizeWorkOrdersPageQuery(query);
  return [
    ...factoryWorkOrdersPagePrefix(organizationId, factoryId),
    [...states].sort().join(","),
    normalized.userId ?? "",
    normalized.unassigned ? "unassigned" : "",
    normalized.results.join(","),
    normalized.lineId ?? "",
    normalized.labelIds?.join(",") ?? "",
  ] as const;
}

export function workOrdersPageQueryFromKey(queryKey: readonly unknown[]): WorkOrdersPageQuery {
  const userId = queryKey[5];
  const resultsJoined = queryKey[7];
  const lineId = queryKey[8];
  const labelIds = queryKey[9];
  return normalizeWorkOrdersPageQuery({
    userId: typeof userId === "string" && userId.length > 0 ? userId : undefined,
    unassigned: queryKey[6] === "unassigned",
    results:
      typeof resultsJoined === "string" && resultsJoined.length > 0
        ? (resultsJoined.split(",") as FactoriesWorkOrderResult[])
        : [],
    lineId: typeof lineId === "string" && lineId.length > 0 ? lineId : undefined,
    labelIds: typeof labelIds === "string" && labelIds ? labelIds.split(",") : undefined,
  });
}

export function workOrdersPageStatesFromKey(queryKey: readonly unknown[]): FactoriesWorkOrderState[] {
  const joined = queryKey[4];
  return typeof joined === "string" && joined ? (joined.split(",") as FactoriesWorkOrderState[]) : [];
}

export function describedOrderBelongsOnPage(
  order: FactoriesWorkOrderSummary,
  states: readonly FactoriesWorkOrderState[],
  query: WorkOrdersPageQuery,
): boolean {
  return (
    order.state !== undefined &&
    states.includes(order.state) &&
    (query.results.length === 0 || (order.result !== undefined && query.results.includes(order.result))) &&
    workOrderMatchesPageQuery(order, query)
  );
}

export function workOrderMatchesUser(
  order: Pick<FactoriesWorkOrderSummary, "assignees" | "createdBy">,
  userId: string,
): boolean {
  if (order.createdBy?.user?.id === userId) {
    return true;
  }
  return (order.assignees ?? []).some((assignee) => assignee.id === userId);
}

export function workOrderMatchesTaskLabels(
  order: Pick<FactoriesWorkOrderSummary, "labels">,
  labelIds: readonly string[],
): boolean {
  return order.labels?.some(({ id }) => id && labelIds.includes(id)) ?? false;
}

export function workOrderMatchesPageQuery(
  order: Pick<FactoriesWorkOrderSummary, "assignees" | "createdBy" | "lineDispatches" | "labels">,
  query: WorkOrdersPageQuery,
): boolean {
  if (query.labelIds?.length && !workOrderMatchesTaskLabels(order, query.labelIds)) {
    return false;
  }
  if (query.lineId && !belongsToLineBoard(order, query.lineId)) {
    return false;
  }
  const isUnassigned = (order.assignees ?? []).every((assignee) => !assignee.id);
  if (query.userId && query.unassigned) {
    return isUnassigned || workOrderMatchesUser(order, query.userId);
  }
  if (query.unassigned) {
    return isUnassigned;
  }
  if (query.userId) {
    return workOrderMatchesUser(order, query.userId);
  }
  return true;
}
