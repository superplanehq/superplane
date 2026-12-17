import type { FactoriesWorkOrder, FactoriesWorkOrderSummary } from "@/api-client";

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
] as const;

export function patchedWorkOrder(
  order: FactoriesWorkOrderSummary,
  described: FactoriesWorkOrder,
): FactoriesWorkOrderSummary {
  const summary: FactoriesWorkOrderSummary = {
    checkScores: (described.checks ?? []).map(({ key, name, score, maxScore }) => ({ key, name, score, maxScore })),
  };
  for (const field of SUMMARY_FIELDS) {
    if (described[field] !== undefined) summary[field] = described[field] as never;
  }
  return { ...order, ...summary, planningSession: described.planningSession, pendingHandoff: described.pendingHandoff };
}
