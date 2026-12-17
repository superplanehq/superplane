import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it } from "bun:test";
import type { FactoriesWorkOrderSummary } from "@/api-client";
import { factoryWorkOrdersPageKey } from "@/pages/factories/lib/workOrderListPagination";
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
  it("keeps the unloaded Backlog adjustment after confirmation until Backlog gets a fresh count", () => {
    const client = new QueryClient();
    const key = factoryWorkOrdersPageKey("org", "factory", ["STATE_DRAFT"]);
    const rows = [{ id: "remaining" }];
    client.setQueryData(key, { pages: [{ orders: rows, hasNextPage: true, totalCount: 4 }], countVersion: 1 });
    const { moves, observe } = pendingDispatch(client);
    const queryHash = client.getQueryCache().find({ queryKey: key })!.queryHash;
    const backlog = (version: number, totalCount: number) =>
      overlayBoardMoves(rows, moves(), (order) => order.state === "STATE_DRAFT", {
        queryHash,
        version,
        totalCount,
        hasMore: true,
      });

    expect(backlog(1, 4).totalCount).toBe(3);
    observe(confirmed);
    expect(backlog(1, 4).totalCount).toBe(3);
    expect(backlog(2, 3).totalCount).toBe(3);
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
      }),
    ).toEqual({ orders: [], totalCount: 0 });
  });
});
