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
  "labels",
  "labelsRevision",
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

export function patchedWorkOrder(
  order: FactoriesWorkOrderSummary,
  described: FactoriesWorkOrder & Pick<FactoriesWorkOrderSummary, "checkScores">,
): FactoriesWorkOrderSummary {
  const checkScores = described.checks?.map(({ key, name, score, maxScore }) => ({ key, name, score, maxScore }));
  const summary: FactoriesWorkOrderSummary = { checkScores: checkScores ?? described.checkScores ?? order.checkScores };
  for (const field of SUMMARY_FIELDS) {
    if (described[field] !== undefined) summary[field] = described[field] as never;
  }
  // An empty repeated field can be absent after the final label is removed.
  if (described.labelsRevision !== undefined) summary.labels = described.labels ?? [];
  return preserveTaskLabels(
    { ...order, ...summary, planningSession: described.planningSession, pendingHandoff: described.pendingHandoff },
    order,
  );
}

// Label changes do not advance updatedAt, including corrections to completed tasks.
export function hasNewerTaskLabels(current: FactoriesWorkOrderSummary, other: FactoriesWorkOrderSummary) {
  return BigInt(current.labelsRevision ?? 0) > BigInt(other.labelsRevision ?? 0);
}

export function preserveTaskLabels<T extends FactoriesWorkOrderSummary>(
  incoming: T,
  cached?: FactoriesWorkOrderSummary | null,
): T {
  if (!cached || !hasNewerTaskLabels(cached, incoming)) return incoming;
  return { ...incoming, labels: cached.labels ?? [], labelsRevision: cached.labelsRevision };
}

export function isNewerTimestamp(current?: string, incoming?: string): boolean {
  if (!current || !incoming) return false;
  const difference = Date.parse(current) - Date.parse(incoming);
  if (difference !== 0) return difference > 0;
  // The API sends protobuf timestamps with up to nine fractional digits.
  const fraction = (value: string) => (value.match(/\.(\d+)/)?.[1] ?? "").padEnd(9, "0");
  return fraction(current) > fraction(incoming);
}

function workOrderComesBefore(order: FactoriesWorkOrderSummary, other: FactoriesWorkOrderSummary): boolean {
  if (isNewerTimestamp(order.updatedAt, other.updatedAt)) return true;
  if (isNewerTimestamp(other.updatedAt, order.updatedAt)) return false;
  return (order.id ?? "") > (other.id ?? "");
}

export function insertIntoLabelFilteredPages(
  pages: WorkOrdersPage[],
  order: FactoriesWorkOrderSummary,
  complete: boolean,
): WorkOrdersPage[] {
  for (const [index, page] of pages.entries()) {
    const position = page.orders.findIndex((row) => workOrderComesBefore(order, row));
    if (position !== -1) {
      const orders = page.orders.slice();
      orders.splice(position, 0, order);
      const next = pages.slice();
      next[index] = { ...page, orders };
      return next;
    }
  }
  // Inserting past the loaded tail can skip unseen rows by advancing the cursor.
  // Partial boards already refetch when membership is unknown.
  const last = pages.at(-1);
  return complete && last ? [...pages.slice(0, -1), { ...last, orders: [...last.orders, order] }] : pages;
}

export function newerSnapshot(
  current: FactoriesWorkOrderSummary | undefined,
  candidate: FactoriesWorkOrderSummary | undefined,
): FactoriesWorkOrderSummary | undefined {
  if (!candidate || !current) return current ?? candidate;
  return isNewerTimestamp(candidate.updatedAt, current.updatedAt)
    ? preserveTaskLabels(candidate, current)
    : preserveTaskLabels(current, candidate);
}

export function newestPageSnapshot(pages: readonly WorkOrdersPage[] | undefined, orderId: string) {
  let newest: FactoriesWorkOrderSummary | undefined;
  for (const page of pages ?? []) {
    newest = newerSnapshot(
      newest,
      page.orders.find(({ id }) => id === orderId),
    );
  }
  return newest;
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
    const newer = row.id && newerSnapshot(row, live.get(row.id));
    if (!newer || newer === row) continue;
    orders ??= page.orders.slice();
    orders[index] = newer;
  }
  return orders ? { ...page, orders } : page;
}
