import type { FactoriesWorkOrderSummary } from "@/api-client";
import { skipToken, useQuery, type QueryClient } from "@tanstack/react-query";
import { isNewerTimestamp } from "./workOrderListSummary";

type Move = { previous: FactoriesWorkOrderSummary; order: FactoriesWorkOrderSummary };
export type OptimisticBoardMove = Move & {
  token: symbol;
  latest?: FactoriesWorkOrderSummary;
  confirmed?: FactoriesWorkOrderSummary;
};

function movesKey(organizationId: string, factoryId: string) {
  return ["factories", organizationId, factoryId, "pending-board-dispatches"] as const;
}

export function useBoardOptimisticMoves(organizationId: string, factoryId: string) {
  return useQuery<OptimisticBoardMove[]>({ queryKey: movesKey(organizationId, factoryId), queryFn: skipToken }).data;
}

export function removeOptimisticBoardMove(
  client: QueryClient,
  organizationId: string,
  factoryId: string,
  id: string,
  token?: symbol,
) {
  client.setQueryData<OptimisticBoardMove[]>(movesKey(organizationId, factoryId), (moves) => {
    const next = moves?.filter((move) => move.order.id !== id || (token && move.token !== token));
    return next?.length === moves?.length ? moves : next;
  });
}

export function recordOptimisticBoardMove(
  client: QueryClient,
  organizationId: string,
  factoryId: string,
  id: string,
  move: Move,
) {
  const key = movesKey(organizationId, factoryId);
  const token = Symbol();
  client.setQueryData<OptimisticBoardMove[]>(key, (moves) => [
    ...(moves ?? []).filter(({ order }) => order.id !== id),
    { ...move, token },
  ]);
  return () => removeOptimisticBoardMove(client, organizationId, factoryId, id, token);
}

export function observeOptimisticBoardMoves(
  client: QueryClient,
  organizationId: string,
  factoryId: string,
  orders: Iterable<FactoriesWorkOrderSummary>,
) {
  const key = movesKey(organizationId, factoryId);
  const moves = client.getQueryData<OptimisticBoardMove[]>(key);
  if (!moves?.length) return;
  const snapshots = new Map(Array.from(orders, (order) => [order.id, order]));
  const next = moves.map((move) => {
    const current = snapshots.get(move.order.id);
    if (!current) return move;
    if (move.confirmed) {
      return isNewerTimestamp(current.updatedAt, move.confirmed.updatedAt) ? { ...move, confirmed: current } : move;
    }
    if (confirmsBoardMove(current, move)) return { ...move, confirmed: current };
    if (isNewerTimestamp(current.updatedAt, (move.latest ?? move.previous).updatedAt))
      return { ...move, latest: current };
    return move;
  });
  if (next.some((move, index) => move !== moves[index])) client.setQueryData(key, next);
}

function confirmsBoardMove(current: FactoriesWorkOrderSummary, { previous, order }: Move) {
  const lineId = order.lineDispatches?.at(-1)?.line?.id;
  return current.lineDispatches?.some((dispatch) => {
    if (!dispatch.id || dispatch.line?.id !== lineId) return false;
    const old = previous.lineDispatches?.find(({ id }) => id === dispatch.id);
    return (
      !old ||
      dispatch.stepExecutions?.some(
        (execution) =>
          execution.id &&
          !old.stepExecutions?.some(({ id, run }) => id === execution.id && run?.id === execution.run?.id),
      )
    );
  });
}

export function overlayBoardMoves(
  rows: FactoriesWorkOrderSummary[],
  moves: OptimisticBoardMove[] | undefined,
  belongs: (order: FactoriesWorkOrderSummary) => boolean = () => true,
  { totalCount, hasMore = false }: { totalCount?: number; hasMore?: boolean } = {},
) {
  for (const move of moves ?? []) {
    const i = rows.findIndex(({ id }) => id === move.order.id);
    const change = pendingBoardChange(move, rows[i]);
    if (!change) continue;
    const { previous, order } = change;
    const included = belongs(order);
    if (totalCount !== undefined) totalCount += Number(included) - Number(i >= 0 || (hasMore && belongs(previous)));
    if (i < 0) {
      if (included) rows = [order, ...rows];
    } else {
      rows = rows.slice();
      rows.splice(i, 1, ...(included ? [order] : []));
    }
  }
  return { orders: rows, totalCount: totalCount === undefined ? undefined : Math.max(0, totalCount) };
}

function pendingBoardChange(move: OptimisticBoardMove, row?: FactoriesWorkOrderSummary) {
  const dispatch = move.order.lineDispatches?.at(-1);
  if (!dispatch || (row && confirmsBoardMove(row, move))) return;
  if (move.confirmed) {
    if (row && isNewerTimestamp(row.updatedAt, move.confirmed.updatedAt)) return;
    return { previous: move.confirmed, order: move.confirmed };
  }
  const latest = move.latest ?? move.previous;
  const previous = row && isNewerTimestamp(row.updatedAt, latest.updatedAt) ? row : latest;
  return {
    previous,
    order: { ...previous, state: move.order.state, lineDispatches: [...(previous.lineDispatches ?? []), dispatch] },
  };
}
