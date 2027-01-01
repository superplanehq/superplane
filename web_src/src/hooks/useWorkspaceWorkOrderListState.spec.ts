import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { afterEach, expect, it, vi } from "bun:test";
import * as api from "@/api-client";
import { factoryQueryKeys } from "./useFactoryData";
import { useDeleteTaskLabel } from "./useTaskLabels";
import { useWorkspaceWorkOrderListState } from "./useWorkspaceWorkOrderListState";

afterEach(() => {
  window.localStorage.clear();
  vi.restoreAllMocks();
});

function labelListResponse(data: api.FactoriesListTaskLabelsResponse) {
  return { data, request: new Request("http://localhost"), response: new Response() };
}

it("loads the label catalog only when the workspace filter menu opens", async () => {
  const client = new QueryClient();
  const label = { id: "a", name: "Security" };
  const fetch = vi.spyOn(api, "factoriesListTaskLabels").mockResolvedValue(labelListResponse({ labels: [label] }));
  const { result } = renderHook(() => useWorkspaceWorkOrderListState("org", "workspace"), {
    wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
  });
  expect(fetch).not.toHaveBeenCalled();
  act(() => result.current.setFilterMenuOpen(true));
  await waitFor(() => expect(result.current.taskLabels?.data).toEqual([label]));
});

it("keeps a saved label skipped by pagination and clears a confirmed deleted label", async () => {
  const client = new QueryClient();
  const firstPage = Array.from({ length: 100 }, (_, i) => ({ id: `label-${i}`, name: `Label ${i}` }));
  const skipped = { id: "skipped", name: "Skipped label" };
  vi.spyOn(api, "factoriesListTaskLabels").mockImplementation(async ({ query }) => {
    const id = query?.labelId;
    // One label from the first page disappears before the second page loads.
    const data = id
      ? { labels: id === skipped.id ? [skipped] : [] }
      : query?.offset === 0
        ? { labels: firstPage, totalCount: 101 }
        : { labels: [], totalCount: 100 };
    return labelListResponse(data);
  });
  const storageKey = "sp:work-orders:filters:workspace";
  window.localStorage.setItem(storageKey, JSON.stringify({ taskLabelIds: [skipped.id, "deleted"] }));

  const { result } = renderHook(() => useWorkspaceWorkOrderListState("org", "workspace"), {
    wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
  });

  await waitFor(() => expect(result.current.filters.taskLabelIds).toEqual([skipped.id]));
  expect(JSON.parse(window.localStorage.getItem(storageKey)!)).toMatchObject({ taskLabelIds: [skipped.id] });
});

it("keeps other workspace filters when a selected label is deleted", async () => {
  const client = new QueryClient();
  const catalog = factoryQueryKeys.taskLabels("org", "workspace");
  const detail = factoryQueryKeys.workOrderDetail("org", "workspace", "42");
  const page = factoryQueryKeys.workOrdersPage("org", "workspace", ["STATE_DRAFT"]);
  const keep = { id: "b", name: "Maintenance" };
  client.setQueryData(catalog, [{ id: "a", name: "Security" }, keep]);
  client.setQueryData(detail, { id: "order" });
  client.setQueryData(page, { pages: [], pageParams: [] });
  vi.spyOn(api, "factoriesDeleteTaskLabel").mockResolvedValue({
    data: {},
  } as Awaited<ReturnType<typeof api.factoriesDeleteTaskLabel>>);
  vi.spyOn(api, "factoriesListTaskLabels").mockImplementation(async ({ query }) =>
    labelListResponse({ labels: query?.labelId ? [] : [keep] }),
  );
  const storageKey = "sp:work-orders:filters:workspace";
  window.localStorage.setItem(storageKey, JSON.stringify({ taskLabelIds: ["a", "b"], lineIds: ["line"] }));
  const { result } = renderHook(
    () => ({
      board: useWorkspaceWorkOrderListState("org", "workspace"),
      deletion: useDeleteTaskLabel("org", "workspace"),
    }),
    {
      wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
    },
  );
  expect(result.current.board.filters.taskLabelIds).toEqual(["a", "b"]);
  await act(() => result.current.deletion.mutateAsync("a"));
  const remaining = { taskLabelIds: ["b"], lineIds: ["line"] };
  await waitFor(() => expect(result.current.board.filters).toMatchObject(remaining));
  expect(JSON.parse(window.localStorage.getItem(storageKey)!)).toMatchObject(remaining);
  expect(client.getQueryData(catalog)).toEqual([keep]);
  expect(client.getQueryState(detail)?.isInvalidated).toBe(true);
  expect(client.getQueryState(page)?.isInvalidated).toBe(true);
});
