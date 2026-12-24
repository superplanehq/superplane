import type { FactoriesWorkOrder } from "@/api-client";
import { QueryClient, type InfiniteData } from "@tanstack/react-query";
import { expect, it } from "bun:test";

import {
  factoryWorkOrdersPageKey,
  flattenWorkOrdersPages,
  getWorkOrdersNextPageParam,
  type WorkOrdersPage,
} from "@/pages/factories/lib/workOrderListPagination";
import { applyWorkOrderToCaches } from "./workOrderListCache";

const selected = factoryWorkOrdersPageKey("org", "factory", ["STATE_CLOSED"], { labelIds: ["fix"] });
const labeled = {
  id: "task-b",
  state: "STATE_CLOSED",
  result: "RESULT_COMPLETED",
  updatedAt: "2026-01-01T00:00:00.123456Z",
  labels: [{ id: "fix" }],
  labelsRevision: "1",
} satisfies FactoriesWorkOrder;
const newest = { ...labeled, id: "task-0", updatedAt: "2026-01-01T00:00:00.123457Z" };

it("inserts a newly labeled Done task in API order across loaded pages", () => {
  const client = new QueryClient();
  const tiedHigher = { ...labeled, id: "task-c" };
  const tiedLower = { ...labeled, id: "task-a" };
  client.setQueryData<InfiniteData<WorkOrdersPage>>(selected, {
    pageParams: [undefined, { beforeId: newest.id }],
    pages: [
      { orders: [newest], hasNextPage: true, totalCount: 3 },
      { orders: [tiedHigher, tiedLower], hasNextPage: false, totalCount: 3 },
    ],
  });

  applyWorkOrderToCaches(client, "org", "factory", labeled.id, labeled);

  const data = client.getQueryData<InfiniteData<WorkOrdersPage>>(selected);
  const orders = flattenWorkOrdersPages(data?.pages);
  expect(orders.map(({ id }) => id)).toEqual([newest.id, tiedHigher.id, labeled.id, tiedLower.id]);
  expect(orders[2]?.updatedAt).toBe(labeled.updatedAt);
  expect(data?.pages[0]?.totalCount).toBe(4);
});

it("refreshes a partial label-filtered Done board without advancing its cursor past unloaded tasks", () => {
  const client = new QueryClient();
  client.setQueryData<InfiniteData<WorkOrdersPage>>(selected, {
    pageParams: [undefined],
    pages: [{ orders: [newest], hasNextPage: true, totalCount: 2 }],
  });

  applyWorkOrderToCaches(client, "org", "factory", labeled.id, labeled);

  const page = client.getQueryData<InfiniteData<WorkOrdersPage>>(selected)?.pages[0];
  expect(page?.orders.map(({ id }) => id)).toEqual([newest.id]);
  expect(getWorkOrdersNextPageParam(page)).toEqual({ beforeId: newest.id });
  expect(client.getQueryState(selected)?.isInvalidated).toBe(true);
});
