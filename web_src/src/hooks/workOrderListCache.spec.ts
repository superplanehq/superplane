import type { FactoriesWorkOrder } from "@/api-client";
import { QueryClient, type InfiniteData } from "@tanstack/react-query";
import { describe, expect, it } from "bun:test";

import {
  factoryWorkOrdersPageKey,
  getWorkOrdersNextPageParam,
  type WorkOrdersPage,
} from "@/pages/factories/lib/workOrderListPagination";

import {
  applyWorkOrderToCaches,
  applyWorkOrderToListCaches,
  patchCachedWorkOrderPages,
  reconcileWorkOrderPageFetch,
  removeWorkOrderFromListCaches,
} from "./workOrderListCache";
import { patchCachedWorkOrderList } from "./workOrderListSummary";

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

  it("prepends a missing row with its source run", () => {
    const next = patchCachedWorkOrderList([{ id: "wo-2", title: "Other" }], "wo-1", {
      id: "wo-1",
      title: "New",
      sourceRunId: "intake-run",
      checks: [],
    });
    expect(next?.map((order) => order.id)).toEqual(["wo-1", "wo-2"]);
    expect(next?.[0]?.sourceRunId).toBe("intake-run");
  });

  it("clears cached scores when the API returns an empty check list", () => {
    const next = patchCachedWorkOrderList([{ id: "wo-1", checkScores: [{ key: "quality", score: 4 }] }], "wo-1", {
      checks: [],
    });
    expect(next?.[0]?.checkScores).toEqual([]);
  });
});

it("moves a task across label filters and keeps its final removal through an older label snapshot", () => {
  const client = new QueryClient();
  const all = factoryWorkOrdersPageKey("org", "factory", ["STATE_OPEN"]);
  const selected = factoryWorkOrdersPageKey("org", "factory", ["STATE_OPEN"], { labelIds: ["security", "fix"] });
  const detail = ["factories", "org", "factory", "work-orders", "task"];
  const task: FactoriesWorkOrder = {
    id: "task",
    state: "STATE_OPEN",
    title: "Fix",
    updatedAt: new Date().toISOString(),
  };
  const labeled = { ...task, labels: [{ id: "fix" }, { id: "security" }], labelsRevision: "9" };
  const removed = { ...task, labelsRevision: "10" };
  client.setQueryData(detail, task);
  client.setQueryData(all, { pageParams: [undefined], pages: [{ orders: [task], totalCount: 1, hasNextPage: false }] });
  client.setQueryData(selected, {
    pageParams: [undefined],
    pages: [{ orders: [], totalCount: 0, hasNextPage: false }],
  });
  const page = (key: readonly unknown[]) => client.getQueryData<InfiniteData<WorkOrdersPage>>(key)?.pages[0];
  applyWorkOrderToCaches(client, "org", "factory", "task", labeled);
  expect(page(selected)).toMatchObject({ totalCount: 1, orders: [labeled] });
  applyWorkOrderToCaches(client, "org", "factory", "task", removed);
  applyWorkOrderToCaches(client, "org", "factory", "task", labeled);
  expect(client.getQueryData<FactoriesWorkOrder>(detail)?.labels ?? []).toEqual([]);
  expect(page(selected)).toMatchObject({ totalCount: 0, orders: [] });
  const renamed = {
    ...labeled,
    updatedAt: new Date(Date.parse(task.updatedAt!) + 1000).toISOString(),
    title: "Renamed",
  };
  applyWorkOrderToListCaches(client, "org", "factory", "task", renamed);
  expect(page(all)?.orders[0]).toMatchObject({ title: "Renamed", labelsRevision: "10" });
  expect(page(all)?.orders[0]?.labels ?? []).toEqual([]);
  expect(page(selected)?.orders).toEqual([]);
});

it("does not reinsert an older task version into a filter it already left", () => {
  const client = new QueryClient();
  const alice = factoryWorkOrdersPageKey("org", "factory", ["STATE_OPEN"], { userId: "alice" });
  const bob = factoryWorkOrdersPageKey("org", "factory", ["STATE_OPEN"], { userId: "bob" });
  const older: FactoriesWorkOrder = {
    id: "task",
    state: "STATE_OPEN",
    assignees: [{ id: "alice" }],
    updatedAt: "2026-01-01T00:00:00Z",
  };
  const newer = { ...older, assignees: [{ id: "bob" }], updatedAt: "2026-01-02T00:00:00Z" };
  client.setQueryData(alice, pages([{ id: "task" }]));
  client.setQueryData(bob, pages([]));
  applyWorkOrderToListCaches(client, "org", "factory", "task", newer);
  applyWorkOrderToListCaches(client, "org", "factory", "task", older);
  expect(client.getQueryData<InfiniteData<WorkOrdersPage>>(alice)?.pages[0]?.orders).toEqual([]);
  expect(client.getQueryData<InfiniteData<WorkOrdersPage>>(bob)?.pages[0]?.orders[0]).toMatchObject(newer);
});

it("recounts when a duplicate archive gains count relevance during a repair", async () => {
  const client = new QueryClient();
  const key = factoryWorkOrdersPageKey("org", "factory", ["STATE_OPEN"]);
  const initial = { pageParams: [undefined], pages: [{ orders: [{ id: "first" }], hasNextPage: true, totalCount: 3 }] };
  client.setQueryData(key, initial);
  const query = client.getQueryCache().find({ queryKey: key })!;
  query.setState({ fetchStatus: "fetching" });
  let finish!: (page: WorkOrdersPage) => void;
  let started!: () => void;
  const startedRepair = new Promise<void>((resolve) => {
    started = resolve;
  });
  const firstCount = new Promise<WorkOrdersPage>((resolve) => {
    finish = resolve;
  });
  const page = initial.pages[0]!;
  let requested = false;
  const refetch = reconcileWorkOrderPageFetch(
    () => initial,
    query,
    { client, signal: new AbortController().signal },
    () => {
      if (requested) return Promise.resolve({ ...page, totalCount: 1 });
      requested = true;
      started();
      return firstCount;
    },
  );
  removeWorkOrderFromListCaches(client, "org", "factory", "known-unloaded");
  removeWorkOrderFromListCaches(client, "org", "factory", "other", {
    order: { state: "STATE_DRAFT" },
    unknownMembershipKeys: [],
  });
  await startedRepair;
  removeWorkOrderFromListCaches(client, "org", "factory", "other");
  finish({ ...page, totalCount: 2 });
  expect((await refetch).pages[0]?.totalCount).toBe(1);
});

it.each([false, true])("bounds archive recounts with membership changes=%s", async (movesCards) => {
  const client = new QueryClient();
  const key = factoryWorkOrdersPageKey("org", "factory", ["STATE_OPEN"]);
  const initial = {
    pageParams: [undefined],
    pages: [{ orders: [{ id: "first" }, { id: "second" }, { id: "third" }], hasNextPage: true, totalCount: 4 }],
  };
  client.setQueryData(key, initial);
  const query = client.getQueryCache().find({ queryKey: key })!;
  query.setState({ fetchStatus: "fetching" });
  let requests = 0;
  const refetch = reconcileWorkOrderPageFetch(
    () => initial,
    query,
    { client, signal: new AbortController().signal },
    async () => {
      if (++requests === 1) {
        applyWorkOrderToListCaches(client, "org", "factory", "first", { state: "STATE_OPEN", title: "Edited title" });
        applyWorkOrderToListCaches(client, "org", "factory", "other", { state: "STATE_DRAFT" });
      }
      const moved = ["second", "third"][requests - 1];
      if (movesCards && moved) {
        applyWorkOrderToListCaches(client, "org", "factory", moved, { state: "STATE_DRAFT" });
      }
      return { ...initial.pages[0]!, totalCount: requests === 1 ? 3 : 2 };
    },
  );
  removeWorkOrderFromListCaches(client, "org", "factory", "unloaded");
  const result = await refetch;
  expect(result.pages[0]?.orders[0]).toMatchObject({ title: "Edited title" });
  expect(result.pages[0]?.orders.map(({ id }) => id)).toEqual(movesCards ? ["first"] : ["first", "second", "third"]);
  expect(result.pages[0]?.totalCount).toBe(movesCards ? 2 : 3);
  expect(requests).toBe(movesCards ? 2 : 1);
});

it("refreshes from the start when replay removes the only fetched row", async () => {
  const client = new QueryClient();
  const key = factoryWorkOrdersPageKey("org", "factory", ["STATE_OPEN"]);
  const first = pages([{ id: "moved" }]);
  client.setQueryData(key, first);
  const query = client.getQueryCache().find({ queryKey: key })!;
  query.setState({ fetchStatus: "fetching" });
  const refetch = reconcileWorkOrderPageFetch(
    () => first,
    query,
    { client, signal: new AbortController().signal },
    async (cursor) => {
      expect(cursor).toBeUndefined();
      return { orders: [{ id: "replacement" }], hasNextPage: true };
    },
  );
  applyWorkOrderToListCaches(client, "org", "factory", "moved", { state: "STATE_DRAFT" });
  const result = await refetch;
  expect(result.pages[0]?.orders).toEqual([{ id: "replacement" }]);
  expect(getWorkOrdersNextPageParam(result.pages[0])).toEqual({ beforeId: "replacement" });
});

it("reuses retained and unchanged fetched pages when loading more", async () => {
  const client = new QueryClient();
  const key = factoryWorkOrdersPageKey("org", "factory", ["STATE_OPEN"]);
  const first = { orders: [{ id: "first" }], hasNextPage: true };
  const next = { orders: [{ id: "last" }], hasNextPage: false };
  client.setQueryData(key, { pages: [first], pageParams: [undefined] });
  const query = client.getQueryCache().find({ queryKey: key })!;
  query.setState({ fetchStatus: "fetching", fetchMeta: { fetchMore: { direction: "forward" } } });

  const result = await reconcileWorkOrderPageFetch(
    () => ({ pages: [first, next], pageParams: [undefined, { beforeId: "first" }] }),
    query,
    { client, signal: new AbortController().signal },
    async () => {
      throw new Error("Unexpected repair request");
    },
  );
  expect(result.pages[0]).toBe(first);
  expect(result.pages[1]).toBe(next);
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
        pages: [{ orders: [{ id: "wo-2", title: "Other", state: "STATE_OPEN" }], hasNextPage: false, totalCount: 1 }],
      },
      "wo-1",
      { id: "wo-1", title: "New", state: "STATE_OPEN", checks: [] },
      ["STATE_OPEN"],
    );
    expect(next?.pages[0]?.orders.map((order) => order.id)).toEqual(["wo-1", "wo-2"]);
    expect(next?.pages[0]?.totalCount).toBe(2);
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
