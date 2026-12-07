import type { FactoriesWorkOrder } from "@/api-client";
import { QueryClient, type InfiniteData } from "@tanstack/react-query";
import { describe, expect, it } from "bun:test";

import {
  factoryWorkOrdersPageKey,
  getWorkOrdersNextPageParam,
  type WorkOrdersPage,
} from "@/pages/factories/lib/workOrderListPagination";

import {
  invalidateRelatedTaskViews,
  invalidateTaskDetails,
  patchCachedWorkOrderList,
  patchCachedWorkOrderPages,
  removeWorkOrderFromListCaches,
} from "./workOrderListCache";

function pages(
  orders: Array<{
    id: string;
    title?: string;
    state?: FactoriesWorkOrder["state"];
    result?: FactoriesWorkOrder["result"];
  }>,
): InfiniteData<WorkOrdersPage> {
  return {
    pageParams: [undefined],
    pages: [{ orders, hasNextPage: true }],
  };
}

describe("patchCachedWorkOrderList", () => {
  it("replaces a matching row", () => {
    const next = patchCachedWorkOrderList(
      [
        { id: "wo-1", title: "Old" },
        { id: "wo-2", title: "Other" },
      ],
      "wo-1",
      {
        id: "wo-1",
        title: "New",
        checks: [],
      },
    );
    expect(next?.[0]).toMatchObject({ id: "wo-1", title: "New" });
    expect(next?.[1]).toEqual({ id: "wo-2", title: "Other" });
  });

  it("clears a card's blocker count when the final blocker is removed", () => {
    const next = patchCachedWorkOrderList([{ id: "ui", relationshipSummary: { openBlockerCount: 1 } }], "ui", {
      id: "ui",
    });
    expect(next?.[0].relationshipSummary).toBeUndefined();
  });

  it("copies pull requests from the described task", () => {
    const next = patchCachedWorkOrderList([{ id: "wo-1", title: "Old", pullRequests: [] }], "wo-1", {
      id: "wo-1",
      title: "New",
      checks: [],
      pullRequests: [
        {
          id: "pr-1",
          workOrderId: "wo-1",
          number: "12",
          url: "https://github.com/acme/app/pull/12",
          state: "STATE_OPEN",
        },
      ],
    });
    expect(next?.[0]?.pullRequests).toEqual([
      {
        id: "pr-1",
        workOrderId: "wo-1",
        number: "12",
        url: "https://github.com/acme/app/pull/12",
        state: "STATE_OPEN",
      },
    ]);
  });

  it("prepends a missing row", () => {
    const next = patchCachedWorkOrderList([{ id: "wo-2", title: "Other" }], "wo-1", {
      id: "wo-1",
      title: "New",
      checks: [],
    });
    expect(next?.map((order) => order.id)).toEqual(["wo-1", "wo-2"]);
  });
});

describe("patchCachedWorkOrderPages", () => {
  it("updates a row that belongs on this page", () => {
    const next = patchCachedWorkOrderPages(
      pages([{ id: "wo-1", title: "Old", state: "STATE_DRAFT" }]),
      "wo-1",
      { id: "wo-1", title: "New", state: "STATE_DRAFT", checks: [] },
      ["STATE_DRAFT"],
    );
    expect(next?.pages[0]?.orders[0]).toMatchObject({ id: "wo-1", title: "New" });
  });

  it("prepends a new row onto the first page", () => {
    const next = patchCachedWorkOrderPages(
      pages([{ id: "wo-2", title: "Other", state: "STATE_DRAFT" }]),
      "wo-1",
      { id: "wo-1", title: "New", state: "STATE_DRAFT", checks: [] },
      ["STATE_DRAFT"],
    );
    expect(next?.pages[0]?.orders.map((order) => order.id)).toEqual(["wo-1", "wo-2"]);
  });

  it("does not prepend a row that is outside the user filter", () => {
    const next = patchCachedWorkOrderPages(
      pages([{ id: "wo-2", title: "Mine", state: "STATE_DRAFT" }]),
      "wo-1",
      { id: "wo-1", title: "Other", state: "STATE_DRAFT", checks: [], assignees: [{ id: "other" }] },
      ["STATE_DRAFT"],
      { userId: "me", unassigned: false, results: [] },
    );
    expect(next?.pages[0]?.orders.map((order) => order.id)).toEqual(["wo-2"]);
  });

  it("removes a row that left this state", () => {
    const next = patchCachedWorkOrderPages(
      pages([{ id: "wo-1", title: "Old", state: "STATE_DRAFT" }]),
      "wo-1",
      { id: "wo-1", title: "New", state: "STATE_OPEN", checks: [] },
      ["STATE_DRAFT"],
    );
    expect(next?.pages[0]?.orders).toEqual([]);
    expect(next?.pages[0]?.totalCount).toBeUndefined();
  });

  it("decrements totalCount when a loaded row leaves this list", () => {
    const next = patchCachedWorkOrderPages(
      {
        pageParams: [undefined, { beforeId: "wo-1" }],
        pages: [
          { orders: [{ id: "wo-1", title: "Old", state: "STATE_DRAFT" }], hasNextPage: true, totalCount: 5 },
          { orders: [{ id: "wo-2", title: "Later", state: "STATE_DRAFT" }], hasNextPage: false, totalCount: 5 },
        ],
      },
      "wo-2",
      { id: "wo-2", title: "New", state: "STATE_OPEN", checks: [] },
      ["STATE_DRAFT"],
    );
    expect(next?.pages[0]?.totalCount).toBe(4);
    expect(next?.pages[1]?.orders).toEqual([]);
  });

  it("increments totalCount when a row joins a fully loaded list", () => {
    const next = patchCachedWorkOrderPages(
      {
        pageParams: [undefined],
        pages: [{ orders: [{ id: "wo-2", title: "Other", state: "STATE_OPEN" }], hasNextPage: false, totalCount: 8 }],
      },
      "wo-1",
      { id: "wo-1", title: "New", state: "STATE_OPEN", checks: [] },
      ["STATE_OPEN"],
    );
    expect(next?.pages[0]?.orders.map((order) => order.id)).toEqual(["wo-1", "wo-2"]);
    expect(next?.pages[0]?.totalCount).toBe(9);
  });

  it("does not increment totalCount when the task may already be on a later page", () => {
    const next = patchCachedWorkOrderPages(
      {
        pageParams: [undefined],
        pages: [{ orders: [{ id: "wo-2", title: "Other", state: "STATE_DRAFT" }], hasNextPage: true, totalCount: 80 }],
      },
      "wo-1",
      { id: "wo-1", title: "Edited", state: "STATE_DRAFT", checks: [] },
      ["STATE_DRAFT"],
    );
    expect(next?.pages[0]?.orders.map((order) => order.id)).toEqual(["wo-1", "wo-2"]);
    expect(next?.pages[0]?.totalCount).toBe(80);
  });

  it("keeps totalCount when a loaded row stays on this list", () => {
    const next = patchCachedWorkOrderPages(
      {
        pageParams: [undefined],
        pages: [{ orders: [{ id: "wo-1", title: "Old", state: "STATE_DRAFT" }], hasNextPage: false, totalCount: 4 }],
      },
      "wo-1",
      { id: "wo-1", title: "New", state: "STATE_DRAFT", checks: [] },
      ["STATE_DRAFT"],
    );
    expect(next?.pages[0]?.totalCount).toBe(4);
  });

  it("removes a row that left this result filter", () => {
    const next = patchCachedWorkOrderPages(
      pages([{ id: "wo-1", title: "Old", state: "STATE_CLOSED", result: "RESULT_COMPLETED" }]),
      "wo-1",
      { id: "wo-1", title: "New", state: "STATE_CLOSED", result: "RESULT_FAILED", checks: [] },
      ["STATE_CLOSED"],
      { unassigned: false, results: ["RESULT_COMPLETED"] },
    );
    expect(next?.pages[0]?.orders).toEqual([]);
  });
});

describe("removeWorkOrderFromListCaches", () => {
  it("removes the task from the full list and from paged lists", () => {
    const queryClient = new QueryClient();
    const listKey = ["factories", "org-1", "factory-1", "work-orders"] as const;
    const pageKey = factoryWorkOrdersPageKey("org-1", "factory-1", ["STATE_OPEN"]);
    queryClient.setQueryData(listKey, [
      { id: "wo-1", title: "Gone" },
      { id: "wo-2", title: "Other" },
    ]);
    queryClient.setQueryData(
      pageKey,
      pages([
        { id: "wo-1", title: "Gone" },
        { id: "wo-2", title: "Other" },
      ]),
    );

    removeWorkOrderFromListCaches(queryClient, "org-1", "factory-1", "wo-1");

    expect(queryClient.getQueryData(listKey)).toEqual([{ id: "wo-2", title: "Other" }]);
    expect(queryClient.getQueryData<InfiniteData<WorkOrdersPage>>(pageKey)?.pages[0]?.orders).toEqual([
      { id: "wo-2", title: "Other" },
    ]);
    expect(queryClient.getQueryState(pageKey)?.isInvalidated).toBe(false);
  });

  it("keeps the previous page cursor when the last loaded page becomes empty", () => {
    const queryClient = new QueryClient();
    const pageKey = factoryWorkOrdersPageKey("org-1", "factory-1", ["STATE_OPEN"]);
    queryClient.setQueryData<InfiniteData<WorkOrdersPage>>(pageKey, {
      pageParams: [undefined, { beforeId: "wo-1" }],
      pages: [
        {
          orders: [
            { id: "wo-2", title: "Earlier" },
            { id: "wo-1", title: "Previous" },
          ],
          hasNextPage: true,
        },
        { orders: [{ id: "wo-gone", title: "Gone" }], hasNextPage: true },
      ],
    });

    removeWorkOrderFromListCaches(queryClient, "org-1", "factory-1", "wo-gone");

    const next = queryClient.getQueryData<InfiniteData<WorkOrdersPage>>(pageKey);
    expect(next).toEqual({
      pageParams: [undefined],
      pages: [
        {
          orders: [
            { id: "wo-2", title: "Earlier" },
            { id: "wo-1", title: "Previous" },
          ],
          hasNextPage: true,
        },
      ],
    });
    expect(getWorkOrdersNextPageParam(next?.pages.at(-1))).toEqual({ beforeId: "wo-1" });
    expect(queryClient.getQueryState(pageKey)?.isInvalidated).toBe(false);
  });

  it("stops paging when the removed task was the last loaded row", () => {
    const queryClient = new QueryClient();
    const pageKey = factoryWorkOrdersPageKey("org-1", "factory-1", ["STATE_OPEN"]);
    queryClient.setQueryData<InfiniteData<WorkOrdersPage>>(pageKey, {
      pageParams: [undefined, { beforeId: "wo-1" }],
      pages: [
        { orders: [{ id: "wo-1", title: "Previous" }], hasNextPage: true },
        { orders: [{ id: "wo-gone", title: "Gone" }], hasNextPage: false },
      ],
    });

    removeWorkOrderFromListCaches(queryClient, "org-1", "factory-1", "wo-gone");

    const next = queryClient.getQueryData<InfiniteData<WorkOrdersPage>>(pageKey);
    expect(next?.pages).toEqual([{ orders: [{ id: "wo-1", title: "Previous" }], hasNextPage: false }]);
    expect(getWorkOrdersNextPageParam(next?.pages.at(-1))).toBeUndefined();
    expect(queryClient.getQueryState(pageKey)?.isInvalidated).toBe(false);
  });

  it("refetches when the only loaded page loses its next cursor", () => {
    const queryClient = new QueryClient();
    const pageKey = factoryWorkOrdersPageKey("org-1", "factory-1", ["STATE_OPEN"]);
    queryClient.setQueryData<InfiniteData<WorkOrdersPage>>(pageKey, {
      pageParams: [undefined],
      pages: [{ orders: [{ id: "wo-gone", title: "Gone" }], hasNextPage: true }],
    });

    removeWorkOrderFromListCaches(queryClient, "org-1", "factory-1", "wo-gone");

    expect(queryClient.getQueryData<InfiniteData<WorkOrdersPage>>(pageKey)?.pages[0]?.orders).toEqual([]);
    expect(queryClient.getQueryState(pageKey)?.isInvalidated).toBe(true);
  });

  it("does not refetch when no further page exists", () => {
    const queryClient = new QueryClient();
    const pageKey = factoryWorkOrdersPageKey("org-1", "factory-1", ["STATE_OPEN"]);
    queryClient.setQueryData<InfiniteData<WorkOrdersPage>>(pageKey, {
      pageParams: [undefined],
      pages: [{ orders: [{ id: "wo-gone", title: "Gone" }], hasNextPage: false }],
    });

    removeWorkOrderFromListCaches(queryClient, "org-1", "factory-1", "wo-gone");

    expect(queryClient.getQueryState(pageKey)?.isInvalidated).toBe(false);
  });

  it("decrements totalCount when a loaded task is deleted", () => {
    const queryClient = new QueryClient();
    const pageKey = factoryWorkOrdersPageKey("org-1", "factory-1", ["STATE_OPEN"]);
    queryClient.setQueryData<InfiniteData<WorkOrdersPage>>(pageKey, {
      pageParams: [undefined],
      pages: [
        {
          orders: [
            { id: "wo-1", title: "Gone" },
            { id: "wo-2", title: "Other" },
          ],
          hasNextPage: false,
          totalCount: 6,
        },
      ],
    });

    removeWorkOrderFromListCaches(queryClient, "org-1", "factory-1", "wo-1");

    expect(queryClient.getQueryData<InfiniteData<WorkOrdersPage>>(pageKey)?.pages[0]?.totalCount).toBe(5);
    expect(queryClient.getQueryState(pageKey)?.isInvalidated).toBe(false);
  });
});

describe("task relationship updates", () => {
  const board = ["factories", "org", "workspace", "work-orders"];
  it("refreshes the parent and blocked task when their prerequisite completes", () => {
    const client = new QueryClient();
    const parent = { id: "parent" };
    const frontend = { id: "frontend" };
    client.setQueryData([...board, parent.id], parent);
    client.setQueryData([...board, frontend.id], frontend);
    client.setQueryData(board, [{ id: "api", state: "STATE_OPEN" }]);
    invalidateRelatedTaskViews(client, "org", "workspace", {
      id: "api",
      state: "STATE_CLOSED",
      result: "RESULT_COMPLETED",
      relationships: { parent, blocking: [frontend] },
    });
    expect(client.getQueryState([...board, parent.id])?.isInvalidated).toBe(true);
    expect(client.getQueryState([...board, frontend.id])?.isInvalidated).toBe(true);
    expect(client.getQueryState(board)?.isInvalidated).toBe(true);
  });

  it("refreshes cached relationship details without reloading unrelated workspaces", () => {
    const client = new QueryClient();
    const here = [...board, "task"];
    const elsewhere = ["factories", "org", "elsewhere", "work-orders", "task"];
    client.setQueryData(here, { id: "task" });
    client.setQueryData(elsewhere, { id: "task" });
    invalidateTaskDetails(client, "org", "workspace");
    expect(client.getQueryState(here)?.isInvalidated).toBe(true);
    expect(client.getQueryState(elsewhere)?.isInvalidated).toBe(false);
  });
});
