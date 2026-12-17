import type { FactoriesWorkOrder, FactoriesWorkOrderSummary } from "@/api-client";
import type { WorkOrdersPage } from "@/pages/factories/lib/workOrderListPagination";
import type { InfiniteData } from "@tanstack/react-query";

const SUMMARY_FIELDS = [
  "id",
  "title",
  "description",
  "state",
  "result",
  "createdAt",
  "updatedAt",
  "assignees",
  "createdBy",
  "totalTokens",
  "totalCostCents",
  "number",
  "key",
  "lineDispatches",
  "statusNotes",
  "origin",
  "totalDurationSeconds",
  "pullRequests",
  "sourceRunId",
  "mcpClient",
  "refinementModel",
] as const;

export function patchedWorkOrder(
  order: FactoriesWorkOrderSummary,
  described: FactoriesWorkOrder & Pick<FactoriesWorkOrderSummary, "checkScores">,
): FactoriesWorkOrderSummary {
  const checkScores = described.checks?.map(({ key, name, score, maxScore }) => ({ key, name, score, maxScore }));
  const summary: FactoriesWorkOrderSummary = { checkScores: checkScores ?? described.checkScores ?? order.checkScores };
  for (const field of SUMMARY_FIELDS) {
    if (described[field] !== undefined) summary[field] = described[field] as never;
  }
  return { ...order, ...summary, planningSession: described.planningSession, pendingHandoff: described.pendingHandoff };
}

export function isNewerTimestamp(current?: string, incoming?: string): boolean {
  if (!current || !incoming) return false;
  const difference = Date.parse(current) - Date.parse(incoming);
  if (difference !== 0) return difference > 0;
  // The API sends protobuf timestamps with up to nine fractional digits.
  const fraction = (value: string) => (value.match(/\.(\d+)/)?.[1] ?? "").padEnd(9, "0");
  return fraction(current) > fraction(incoming);
}

export function boardOrderIsNewer(data: { pages: WorkOrdersPage[] } | undefined, orderId: string, updatedAt?: string) {
  return data?.pages.some((page) =>
    page.orders.some((order) => order.id === orderId && isNewerTimestamp(order.updatedAt, updatedAt)),
  );
}

export function newerSnapshot(
  current: FactoriesWorkOrderSummary | undefined,
  candidate: FactoriesWorkOrderSummary | undefined,
): FactoriesWorkOrderSummary | undefined {
  return candidate && (!current || isNewerTimestamp(candidate.updatedAt, current.updatedAt)) ? candidate : current;
}

export function preserveNewerRows<T>(
  data: InfiniteData<WorkOrdersPage, T>,
  current: InfiniteData<WorkOrdersPage> | undefined,
): InfiniteData<WorkOrdersPage, T> {
  if (!current || data === current) return data;
  const live = new Map<string, FactoriesWorkOrderSummary>();
  for (const page of current.pages) {
    for (const row of page.orders) {
      if (row.id) live.set(row.id, newerSnapshot(row, live.get(row.id)) ?? row);
    }
  }
  return {
    ...data,
    pages: data.pages.map((page) => preserveNewerPage(page, live)),
  };
}

function preserveNewerPage(page: WorkOrdersPage, live: Map<string, FactoriesWorkOrderSummary>): WorkOrdersPage {
  let orders: FactoriesWorkOrderSummary[] | undefined;
  for (const [index, row] of page.orders.entries()) {
    const newer = row.id && live.get(row.id);
    if (!newer || !isNewerTimestamp(newer.updatedAt, row.updatedAt)) continue;
    orders ??= page.orders.slice();
    orders[index] = newer;
  }
  return orders ? { ...page, orders } : page;
}
