import type { FactoriesWorkOrderSummary } from "@/api-client";
import { factoryWorkOrdersPagePrefix } from "@/pages/factories/lib/workOrderListPagination";
import { skipToken, useQuery, type QueryClient } from "@tanstack/react-query";
import type { BoardPages } from "./workOrderBoardRepair";
import { isNewerTimestamp } from "./workOrderListSummary";

type Move = { previous: FactoriesWorkOrderSummary; order: FactoriesWorkOrderSummary };
export type OptimisticBoardMove = Move & {
  token: symbol;
  countVersions: Map<string, number>;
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
  const countVersions = new Map<string, number>();
  for (const query of client.getQueryCache().findAll({
    queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId),
  })) {
    const data = query.state.data as BoardPages | undefined;
    if (
      data?.pages[0]?.totalCount !== undefined &&
      !data.pages.some((page) => page.orders.some((row) => row.id === id))
    ) {
      countVersions.set(query.queryHash, data.countVersion ?? 0);
    }
  }
  client.setQueryData<OptimisticBoardMove[]>(key, (moves) => [
    ...(moves ?? []).filter(({ order }) => order.id !== id),
    { ...move, token, countVersions },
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
    const latest = move.latest ?? move.previous;
    if (isNewerTimestamp(latest.updatedAt, current.updatedAt)) return move;
    if (confirmsBoardMove(current, move)) return { ...move, confirmed: current };
    if (isNewerTimestamp(current.updatedAt, latest.updatedAt)) return { ...move, latest: current };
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
  countBasis?: { totalCount?: number; hasMore?: boolean; queryHash: string; version: number },
) {
  let totalCount = countBasis?.totalCount;
  const hasUnloadedRows = countBasis?.hasMore || (totalCount !== undefined && totalCount > rows.length);
  for (const move of moves ?? []) {
    const i = rows.findIndex(({ id }) => id === move.order.id);
    const order = pendingBoardOrder(move, rows[i]);
    if (!order) continue;
    const included = belongs(order);
    if (totalCount !== undefined && countBasis) {
      if (i >= 0 || !hasUnloadedRows) {
        totalCount += Number(included) - Number(i >= 0);
      } else if (included !== belongs(move.previous)) {
        // A fresh count cannot tell us whether it includes a task outside the loaded rows.
        totalCount =
          move.countVersions.get(countBasis.queryHash) === countBasis.version
            ? totalCount + (included ? 1 : -1)
            : undefined;
      }
    }
    if (i < 0) {
      if (included) rows = [order, ...rows];
    } else {
      rows = rows.slice();
      rows.splice(i, 1, ...(included ? [order] : []));
    }
  }
  return { orders: rows, totalCount: totalCount === undefined ? undefined : Math.max(0, totalCount) };
}

function pendingBoardOrder(move: OptimisticBoardMove, row?: FactoriesWorkOrderSummary) {
  if (move.confirmed) {
    if (!row || isNewerTimestamp(move.confirmed.updatedAt, row.updatedAt)) return move.confirmed;
    if (isNewerTimestamp(row.updatedAt, move.confirmed.updatedAt) || confirmsBoardMove(row, move)) return;
    return move.confirmed;
  }
  const dispatch = move.order.lineDispatches?.at(-1);
  if (!dispatch) return;
  const latest = move.latest ?? move.previous;
  if (row && !isNewerTimestamp(latest.updatedAt, row.updatedAt) && confirmsBoardMove(row, move)) return;
  const previous = row && isNewerTimestamp(row.updatedAt, latest.updatedAt) ? row : latest;
  return { ...previous, state: move.order.state, lineDispatches: [...(previous.lineDispatches ?? []), dispatch] };
}
