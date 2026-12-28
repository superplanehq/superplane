import type { FactoriesWorkOrderSummary } from "@/api-client";
import {
  describedOrderBelongsOnPage,
  factoryWorkOrdersPagePrefix,
  workOrdersPageQueryFromKey,
  workOrdersPageStatesFromKey,
} from "@/pages/factories/lib/workOrderListPagination";
import { skipToken, useQuery, type QueryClient } from "@tanstack/react-query";
import {
  boardCountIsUnknown,
  knownCountedMembership,
  nextBoardCountVersion,
  type BoardPages,
} from "./workOrderBoardRepair";
import { isNewerTimestamp, newerSnapshot, preserveTaskLabels } from "./workOrderListSummary";

type Move = { previous: FactoriesWorkOrderSummary; order: FactoriesWorkOrderSummary };
export type OptimisticBoardMove = Move & {
  token: symbol;
  startedAtVersion: number;
  countVersions: Map<string, number>;
  latest?: FactoriesWorkOrderSummary;
  confirmed?: FactoriesWorkOrderSummary;
  confirmedAtVersion?: number;
  membershipVersions?: Map<string, number>;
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
    { ...move, token, countVersions, startedAtVersion: nextBoardCountVersion() },
  ]);
  return {
    clear: () => removeOptimisticBoardMove(client, organizationId, factoryId, id, token),
    confirm: (order: FactoriesWorkOrderSummary) => {
      client.setQueryData<OptimisticBoardMove[]>(key, (moves) =>
        moves?.map((move) =>
          move.token === token && !move.confirmed
            ? { ...move, confirmed: order, confirmedAtVersion: nextBoardCountVersion() }
            : move,
        ),
      );
    },
  };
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
      const confirmed = newerSnapshot(move.confirmed, current);
      if (!confirmed || confirmed === move.confirmed) return move;
      const membershipVersions = new Map(move.membershipVersions);
      for (const { queryKey, queryHash } of client.getQueryCache().findAll({
        queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId),
      })) {
        const states = workOrdersPageStatesFromKey(queryKey);
        const filters = workOrdersPageQueryFromKey(queryKey);
        const wasMember = describedOrderBelongsOnPage(move.confirmed, states, filters);
        if (describedOrderBelongsOnPage(confirmed, states, filters) !== wasMember) {
          membershipVersions.set(queryHash, nextBoardCountVersion());
        }
      }
      return { ...move, confirmed, membershipVersions };
    }
    const latest = move.latest ?? move.previous;
    if (!isNewerTimestamp(latest.updatedAt, current.updatedAt) && confirmsBoardMove(current, move)) {
      return { ...move, confirmed: preserveTaskLabels(current, latest), confirmedAtVersion: nextBoardCountVersion() };
    }
    const next = newerSnapshot(latest, current);
    if (next !== latest) return { ...move, latest: next };
    return move;
  });
  if (next.some((move, index) => move !== moves[index])) client.setQueryData(key, next);
  return next;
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

type CountBasis = {
  totalCount?: number;
  hasMore?: boolean;
  queryHash: string;
  version: number;
  finishedVersion?: number;
  countedRows?: string[];
  countedAllRows?: boolean;
  countedUpdates?: Record<string, boolean | null>;
  countStale?: boolean;
};

export function overlayBoardMoves(
  rows: FactoriesWorkOrderSummary[],
  moves: OptimisticBoardMove[] | undefined,
  belongs: (order: FactoriesWorkOrderSummary) => boolean = () => true,
  countBasis?: CountBasis,
) {
  let totalCount: number | null | undefined = countBasis?.totalCount;
  const hasUnloadedRows = Boolean(countBasis?.hasMore || (totalCount ?? 0) > rows.length);
  if (boardCountIsUnknown(countBasis)) totalCount = null;
  for (const move of moves ?? []) {
    const i = rows.findIndex(({ id }) => id === move.order.id);
    const overlay = pendingBoardOrder(move, rows[i]);
    const order = overlay ?? rows[i];
    if (!order) continue;
    const included = belongs(order);
    totalCount = overlayMoveCount(totalCount, move, countBasis, {
      loaded: i >= 0,
      hasUnloadedRows,
      included,
      belongs,
    });
    rows = applyBoardOverlay(rows, i, overlay, included);
  }
  return { orders: rows, totalCount: typeof totalCount === "number" ? Math.max(0, totalCount) : totalCount };
}

function applyBoardOverlay(
  rows: FactoriesWorkOrderSummary[],
  index: number,
  overlay: FactoriesWorkOrderSummary | undefined,
  included: boolean,
) {
  if (index < 0) return overlay && included ? [overlay, ...rows] : rows;
  if (included && !overlay) return rows;
  const next = rows.slice();
  next.splice(index, 1, ...(included && overlay ? [overlay] : []));
  return next;
}

function overlayMoveCount(
  total: number | null | undefined,
  move: OptimisticBoardMove,
  basis: CountBasis | undefined,
  {
    loaded,
    hasUnloadedRows,
    included,
    belongs,
  }: {
    loaded: boolean;
    hasUnloadedRows: boolean;
    included: boolean;
    belongs: (order: FactoriesWorkOrderSummary) => boolean;
  },
) {
  if (typeof total !== "number" || !basis) return total;
  const counted = countedBoardMembership(move, basis, {
    included,
    initiallyIncluded: belongs(move.previous),
    loaded,
    hasUnloadedRows,
    observed: !move.confirmed || belongs(move.confirmed) === included,
  });
  return counted === undefined ? null : total + Number(included) - Number(counted);
}

export function countedBoardMembership(
  move: OptimisticBoardMove,
  basis: CountBasis,
  {
    included,
    initiallyIncluded,
    loaded,
    hasUnloadedRows,
    observed = true,
  }: { included: boolean; initiallyIncluded: boolean; loaded: boolean; hasUnloadedRows: boolean; observed?: boolean },
) {
  const known = knownCountedMembership(basis, move.order.id);
  if (known !== undefined) return known ?? undefined;
  if (!basis.version && (loaded || !hasUnloadedRows)) return loaded;
  return countedMembershipFromOrdering(move, basis, included, initiallyIncluded, observed);
}

function countedMembershipFromOrdering(
  move: OptimisticBoardMove,
  basis: CountBasis,
  included: boolean,
  initiallyIncluded: boolean,
  observed: boolean,
) {
  const { queryHash, version, finishedVersion = version } = basis;
  if (move.countVersions.get(queryHash) === version || finishedVersion < move.startedAtVersion)
    return initiallyIncluded;
  if (!observed) return;
  // Observation is an upper bound on a server change, never a lower bound.
  const membershipVersion = move.membershipVersions?.get(queryHash);
  if (membershipVersion !== undefined) return version > membershipVersion ? included : undefined;
  if (included === initiallyIncluded || version > (move.confirmedAtVersion ?? Infinity)) return included;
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
