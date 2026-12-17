import type { FactoriesWorkOrderSummary } from "@/api-client";
import {
  describedOrderBelongsOnPage,
  factoryWorkOrdersPagePrefix,
  workOrdersPageQueryFromKey,
  workOrdersPageStatesFromKey,
} from "@/pages/factories/lib/workOrderListPagination";
import { skipToken, useQuery, type QueryClient } from "@tanstack/react-query";
import { nextBoardCountVersion, type BoardPages } from "./workOrderBoardRepair";
import { isNewerTimestamp } from "./workOrderListSummary";

type Move = { previous: FactoriesWorkOrderSummary; order: FactoriesWorkOrderSummary };
type MembershipChange = { version: number; updatedAt?: string; wasMember: boolean };
export type OptimisticBoardMove = Move & {
  token: symbol;
  startedAtVersion: number;
  countVersions: Map<string, number>;
  latest?: FactoriesWorkOrderSummary;
  confirmed?: FactoriesWorkOrderSummary;
  confirmedAtVersion?: number;
  membershipChanges?: Map<string, MembershipChange[]>;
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
      if (!isNewerTimestamp(current.updatedAt, move.confirmed.updatedAt)) return move;
      const membershipChanges = new Map(move.membershipChanges);
      for (const { queryKey, queryHash } of client.getQueryCache().findAll({
        queryKey: factoryWorkOrdersPagePrefix(organizationId, factoryId),
      })) {
        const states = workOrdersPageStatesFromKey(queryKey);
        const filters = workOrdersPageQueryFromKey(queryKey);
        const wasMember = describedOrderBelongsOnPage(move.confirmed, states, filters);
        if (describedOrderBelongsOnPage(current, states, filters) !== wasMember) {
          const change = { version: nextBoardCountVersion(), updatedAt: current.updatedAt, wasMember };
          membershipChanges.set(queryHash, [...(membershipChanges.get(queryHash) ?? []), change]);
        }
      }
      return { ...move, confirmed: current, membershipChanges };
    }
    const latest = move.latest ?? move.previous;
    if (isNewerTimestamp(latest.updatedAt, current.updatedAt)) return move;
    if (confirmsBoardMove(current, move)) {
      return { ...move, confirmed: current, confirmedAtVersion: nextBoardCountVersion() };
    }
    if (isNewerTimestamp(current.updatedAt, latest.updatedAt)) return { ...move, latest: current };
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
  countedBy?: string;
  countedUpdates?: Record<string, boolean>;
};

export function overlayBoardMoves(
  rows: FactoriesWorkOrderSummary[],
  moves: OptimisticBoardMove[] | undefined,
  belongs: (order: FactoriesWorkOrderSummary) => boolean = () => true,
  countBasis?: CountBasis,
) {
  let totalCount: number | null | undefined = countBasis?.totalCount;
  const hasUnloadedRows = countBasis?.hasMore || (totalCount !== undefined && totalCount > rows.length);
  for (const move of moves ?? []) {
    const i = rows.findIndex(({ id }) => id === move.order.id);
    const order = pendingBoardOrder(move, rows[i]);
    if (!order) continue;
    const included = belongs(order);
    totalCount = overlayMoveCount(totalCount, move, countBasis, {
      loaded: i >= 0,
      hasUnloadedRows,
      included,
      belongs,
    });
    if (i < 0) {
      if (included) rows = [order, ...rows];
    } else {
      rows = rows.slice();
      rows.splice(i, 1, ...(included ? [order] : []));
    }
  }
  return { orders: rows, totalCount: typeof totalCount === "number" ? Math.max(0, totalCount) : totalCount };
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
  if (loaded || !hasUnloadedRows) return total + Number(included) - Number(loaded);
  const counted = countedBoardMembership(move, basis, included, belongs(move.previous));
  return counted === undefined ? null : total + Number(included) - Number(counted);
}

function countedBoardMembership(
  move: OptimisticBoardMove,
  { queryHash, version, finishedVersion = version, countedBy, countedUpdates }: CountBasis,
  included: boolean,
  initiallyIncluded: boolean,
) {
  const id = move.order.id;
  if (id && countedUpdates && Object.prototype.hasOwnProperty.call(countedUpdates, id)) return countedUpdates[id];
  if (move.countVersions.get(queryHash) === version || finishedVersion < move.startedAtVersion)
    return initiallyIncluded;

  // For a later server move, compare server timestamps to prove that the count predates it.
  let member = included;
  const changes = move.membershipChanges?.get(queryHash) ?? [];
  for (let i = changes.length - 1; i >= 0; i--) {
    const change = changes[i]!;
    if (version > change.version) return member;
    if (!isNewerTimestamp(change.updatedAt, countedBy)) return;
    member = change.wasMember;
  }
  if (member === initiallyIncluded || (move.confirmedAtVersion !== undefined && version > move.confirmedAtVersion)) {
    return member;
  }
}

export function countAfterBoardPatch(
  move: OptimisticBoardMove,
  countBasis: CountBasis,
  wasLoaded: boolean,
  isLoaded: boolean,
  initiallyIncluded: boolean,
) {
  if (countBasis.totalCount === undefined || wasLoaded === isLoaded) return;
  const counted = countedBoardMembership(move, countBasis, isLoaded, initiallyIncluded);
  // When a loaded row leaves, the existing cache patch counts the removal.
  if (counted === undefined && !wasLoaded) return;
  return Math.max(0, countBasis.totalCount + Number(isLoaded) - Number(counted ?? wasLoaded));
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
