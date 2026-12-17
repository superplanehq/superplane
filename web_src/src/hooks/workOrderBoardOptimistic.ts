import type { FactoriesWorkOrderSummary } from "@/api-client";
import type { QueryClient } from "@tanstack/react-query";

const pendingMoves = new WeakMap<QueryClient, Map<string, Map<string, FactoriesWorkOrderSummary>>>();

export function boardOptimisticMoves(client: QueryClient, organizationId: string, factoryId: string) {
  return pendingMoves.get(client)?.get(JSON.stringify([organizationId, factoryId]));
}

export function recordOptimisticBoardMove(
  client: QueryClient,
  organizationId: string,
  factoryId: string,
  orderId: string,
  order: FactoriesWorkOrderSummary,
) {
  const factories = pendingMoves.get(client) ?? new Map();
  const key = JSON.stringify([organizationId, factoryId]);
  const moves = factories.get(key) ?? new Map();
  pendingMoves.set(client, factories);
  factories.set(key, moves);
  moves.set(orderId, order);
  return () => {
    if (moves.get(orderId) === order) moves.delete(orderId);
    if (moves.size === 0) factories.delete(key);
  };
}
