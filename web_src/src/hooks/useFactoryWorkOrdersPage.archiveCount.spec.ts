import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "bun:test";
import { createElement, type ReactNode } from "react";

import { BOARD_BACKLOG_STATES } from "@/pages/factories/lib/workOrderListPagination";
const { factoriesListWorkOrders } = vi.hoisted(() => ({ factoriesListWorkOrders: vi.fn() }));
vi.mock("@/api-client", () => ({ factoriesListWorkOrders }));

import { factoryQueryKeys, useFactoryWorkOrdersPage } from "./useFactoryData";
import type { BoardPages } from "./workOrderBoardRepair";
import { updateWorkOrderListsAfterArchive } from "./workOrderListCache";

const first = { id: "first", state: "STATE_DRAFT" as const };
const task = { ...first, id: "task" };

function mockArchivePages(scenario: string, terminal: boolean) {
  const pageError = new Error("Could not load more tasks");
  factoriesListWorkOrders.mockResolvedValueOnce({
    data: {
      orders: terminal ? [first] : scenario === "interrupted" ? [first, task] : [task, first],
      hasNextPage: true,
      totalCount: 4,
    },
  });
  if (terminal)
    factoriesListWorkOrders.mockResolvedValueOnce({ data: { orders: [task], hasNextPage: false, totalCount: 4 } });
  if (scenario === "pending") factoriesListWorkOrders.mockRejectedValueOnce(pageError);
  if (scenario === "interrupted")
    factoriesListWorkOrders.mockReturnValueOnce(new Promise(() => {})).mockRejectedValueOnce(pageError);
  if (scenario === "terminal unmount" || scenario === "terminal replacement") {
    factoriesListWorkOrders.mockImplementationOnce(
      ({ signal }: { signal: AbortSignal }) =>
        new Promise((_, reject) => signal.addEventListener("abort", () => reject(signal.reason), { once: true })),
    );
  }
  if (scenario === "terminal replacement") factoriesListWorkOrders.mockRejectedValueOnce(pageError);
  factoriesListWorkOrders.mockResolvedValueOnce({ data: { orders: [first], hasNextPage: true, totalCount: 3 } });
}

beforeEach(() => {
  factoriesListWorkOrders.mockReset();
});

const archiveScenarios = ["idle", "pending", "interrupted", "terminal", "terminal unmount", "terminal replacement"];
it.each(archiveScenarios)("repairs an unknown archived row's total: %s", async (scenario) => {
  const terminal = scenario.startsWith("terminal");
  const unmounting = scenario === "terminal unmount";
  const expectAbort = unmounting || scenario === "terminal replacement";
  mockArchivePages(scenario, terminal);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const key = factoryQueryKeys.workOrdersPage("org", "factory", BOARD_BACKLOG_STATES);
  const { result, unmount } = renderHook(() => useFactoryWorkOrdersPage("org", "factory", BOARD_BACKLOG_STATES, 2), {
    wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
  });
  await waitFor(() => expect(result.current.totalCount).toBe(4));
  const loadMore = result.current.fetchNextPage;
  if (terminal) await act(() => loadMore());
  act(() => client.setQueryData<BoardPages>(key, (data) => data && { ...data, countedUpdates: { task: null } }));
  await waitFor(() => expect(result.current.totalCount).toBeNull());

  act(() => {
    if (scenario !== "idle") void loadMore();
    updateWorkOrderListsAfterArchive(client, "org", "factory", task.id);
  });

  if (expectAbort) {
    await waitFor(() => expect(factoriesListWorkOrders).toHaveBeenCalledTimes(3));
    const signal = factoriesListWorkOrders.mock.calls[2]?.[0].signal;
    if (unmounting) unmount();
    else await act(() => client.invalidateQueries({ queryKey: key }));
    expect(signal.aborted).toBe(true);
    if (unmounting) return;
  }
  await waitFor(() => expect(result.current.totalCount).toBe(3));
  expect(result.current.orders).toEqual([first]);
  expect(result.current.isFetchNextPageError).toBe(scenario === "pending" || scenario === "interrupted");
  expect(result.current.hasNextPage).toBe(!terminal);
  if (scenario === "interrupted") expect(factoriesListWorkOrders.mock.calls[2]?.[0].query.beforeId).toBe(first.id);
  expect(factoriesListWorkOrders.mock.calls.at(-1)?.[0].query.limit).toBe(1);
});
