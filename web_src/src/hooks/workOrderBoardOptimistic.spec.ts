import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it } from "bun:test";
import type { FactoriesWorkOrderSummary } from "@/api-client";
import { factoryWorkOrdersPageKey } from "@/pages/factories/lib/workOrderListPagination";
import { nextBoardCountVersion } from "./workOrderBoardRepair";
import {
  observeOptimisticBoardMoves,
  overlayBoardMoves,
  recordOptimisticBoardMove,
  type OptimisticBoardMove,
} from "./workOrderBoardOptimistic";

const previous = { id: "task", state: "STATE_DRAFT", updatedAt: "2026-01-01T00:00:00Z" } as const;
const dispatch = { id: "new-dispatch", line: { id: "line" } };
const optimistic: FactoriesWorkOrderSummary = {
  ...previous,
  state: "STATE_OPEN",
  lineDispatches: [{ line: dispatch.line }],
};
const confirmed: FactoriesWorkOrderSummary = {
  ...optimistic,
  updatedAt: "2026-01-03T00:00:00Z",
  lineDispatches: [dispatch],
};

function pendingDispatch(client = new QueryClient()) {
  recordOptimisticBoardMove(client, "org", "factory", previous.id, { previous, order: optimistic });
  const moves = () =>
    client.getQueryData<OptimisticBoardMove[]>(["factories", "org", "factory", "pending-board-dispatches"]);
  const observe = (order: FactoriesWorkOrderSummary) => observeOptimisticBoardMoves(client, "org", "factory", [order]);
  return { moves, observe };
}

describe("dispatch overlays", () => {
  it("updates label membership while dispatch is pending and after confirmation", () => {
    const { moves, observe } = pendingDispatch();
    const selected = () =>
      overlayBoardMoves([], moves(), (task) => !!task.labels?.some(({ id }) => id === "fix")).orders;
    observe({ ...previous, labelsRevision: "1", labels: [{ id: "fix" }] });
    expect(selected()).toHaveLength(1);
    observe(confirmed);
    expect(selected()[0]?.lineDispatches).toEqual([dispatch]);
    observe({ ...confirmed, labelsRevision: "2" });
    expect(selected()).toEqual([]);
  });

  it("keeps the unloaded Backlog adjustment after confirmation until Backlog gets a fresh count", () => {
    const client = new QueryClient();
    const key = factoryWorkOrdersPageKey("org", "factory", ["STATE_DRAFT"]);
    const rows = [{ id: "remaining" }];
    const initial = nextBoardCountVersion();
    client.setQueryData(key, { pages: [{ orders: rows, hasNextPage: true, totalCount: 4 }], countVersion: initial });
    const recount = nextBoardCountVersion();
    const recountFinished = nextBoardCountVersion();
    const { moves, observe } = pendingDispatch(client);
    const queryHash = client.getQueryCache().find({ queryKey: key })!.queryHash;
    const backlog = (version: number, totalCount: number, finishedVersion = version) =>
      overlayBoardMoves(rows, moves(), (order) => order.state === "STATE_DRAFT", {
        queryHash,
        version,
        finishedVersion,
        totalCount,
        hasMore: true,
      });

    expect(backlog(initial, 4).totalCount).toBe(3);
    expect(backlog(recount, 3, recountFinished).totalCount).toBe(2);
    observe(confirmed);
    expect(backlog(initial, 4).totalCount).toBe(3);
    expect(backlog(recount, 3, nextBoardCountVersion()).totalCount).toBeNull();
    expect(backlog(nextBoardCountVersion(), 3).totalCount).toBe(3);
  });

  it("keeps an incoming card visible without reporting an uncertain total after an unrelated recount", () => {
    const client = new QueryClient();
    const key = factoryWorkOrdersPageKey("org", "factory", ["STATE_OPEN"]);
    const rows = [{ id: "other" }];
    const initial = nextBoardCountVersion();
    client.setQueryData(key, { pages: [{ orders: rows, hasNextPage: true, totalCount: 20 }], countVersion: initial });
    const { moves } = pendingDispatch(client);
    const queryHash = client.getQueryCache().find({ queryKey: key })!.queryHash;
    const open = (version: number, totalCount: number) =>
      overlayBoardMoves(rows, moves(), (order) => order.state === "STATE_OPEN", {
        queryHash,
        version,
        totalCount,
        hasMore: true,
      });

    expect(open(initial, 20).totalCount).toBe(21);
    expect(open(nextBoardCountVersion(), 19)).toEqual({ orders: [optimistic, ...rows], totalCount: null });
  });

  it("does not confirm from old dispatch history after a newer live edit", () => {
    const { moves, observe } = pendingDispatch();
    const edit = { ...previous, title: "Live title", updatedAt: confirmed.updatedAt };
    const stale = {
      ...confirmed,
      updatedAt: "2026-01-02T00:00:00Z",
      lineDispatches: [{ ...dispatch, id: "old-dispatch" }],
    };
    observe(edit);
    observe(stale);

    expect(overlayBoardMoves([stale], moves()).orders).toEqual([
      { ...optimistic, title: edit.title, updatedAt: edit.updatedAt },
    ]);
    observe(confirmed);
    expect(overlayBoardMoves([], moves()).orders).toEqual([confirmed]);
  });

  it("removes a stale Open copy even when it contains the confirmed dispatch", () => {
    const { moves, observe } = pendingDispatch();
    const done = { ...confirmed, state: "STATE_CLOSED" as const, updatedAt: "2026-01-04T00:00:00Z" };
    observe(confirmed);
    observe(done);

    expect(
      overlayBoardMoves([confirmed], moves(), (order) => order.state === "STATE_OPEN", {
        queryHash: "open",
        version: 1,
        totalCount: 1,
        countedRows: [previous.id],
      }),
    ).toEqual({ orders: [], totalCount: 0 });
  });

  it("hides an overlapping Done count even when the writer's timestamp is ahead", () => {
    const client = new QueryClient();
    const { moves, observe } = pendingDispatch(client);
    const key = factoryWorkOrdersPageKey("org", "factory", ["STATE_CLOSED"]);
    const rows = [{ id: "other" }];
    observe(confirmed);
    const beforeClose = nextBoardCountVersion();
    client.setQueryData(key, {
      pages: [{ orders: rows, hasNextPage: true, totalCount: 20 }],
      countVersion: beforeClose,
    });
    const queryHash = client.getQueryCache().find({ queryKey: key })!.queryHash;
    const done = { ...confirmed, state: "STATE_CLOSED" as const, updatedAt: "2026-01-04T00:00:00Z" };
    const column = (version: number, totalCount: number) => {
      const basis = {
        queryHash,
        version,
        totalCount,
        hasMore: true,
        // An older server may still send this timestamp; it cannot establish membership.
        countedBy: "2026-01-03T01:00:00Z",
      };
      return overlayBoardMoves(rows, moves(), (order) => order.state === "STATE_CLOSED", basis);
    };

    expect(column(beforeClose, 20)).toEqual({ orders: rows, totalCount: 20 });
    observe(done);
    expect(column(beforeClose, 20)).toEqual({ orders: [done, ...rows], totalCount: null });
    const afterClose = nextBoardCountVersion();
    const edited = { ...done, title: "Edited task", updatedAt: "2026-01-05T00:00:00Z" };
    observe(edited);
    expect(column(afterClose, 21)).toEqual({ orders: [edited, ...rows], totalCount: 21 });
  });
});
