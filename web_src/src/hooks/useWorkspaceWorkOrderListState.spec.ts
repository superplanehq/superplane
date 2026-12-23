import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { afterEach, expect, it, vi } from "bun:test";
import * as api from "@/api-client";
import { factoryQueryKeys } from "./useFactoryData";
import { useWorkspaceWorkOrderListState } from "./useWorkspaceWorkOrderListState";

let enabled = false;
vi.mock("./useTaskLabelsEnabled", () => ({ useTaskLabelsEnabled: () => enabled }));

afterEach(() => {
  window.localStorage.clear();
  vi.restoreAllMocks();
});

it("keeps a saved label filter dormant until the organization enables task labels", async () => {
  const client = new QueryClient();
  const label = { id: "a", name: "Security" };
  const key = factoryQueryKeys.taskLabels("org", "workspace");
  const fetch = vi.spyOn(api, "factoriesListTaskLabels").mockResolvedValue({
    data: { labels: [label] },
  } as Awaited<ReturnType<typeof api.factoriesListTaskLabels>>);
  window.localStorage.setItem("sp:work-orders:filters:workspace", JSON.stringify({ taskLabelIds: ["a"] }));
  const { result, rerender } = renderHook(() => useWorkspaceWorkOrderListState("org", "workspace"), {
    wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
  });
  act(() => result.current.setFilterMenuOpen(true));
  expect(result.current.filters.taskLabelIds).toEqual([]);
  expect(result.current.taskLabels).toBeUndefined();
  expect(fetch).not.toHaveBeenCalled();
  enabled = true;
  rerender();
  await waitFor(() => expect(result.current.taskLabels?.data).toEqual([label]));
  expect(result.current.filters.taskLabelIds).toEqual(["a"]);
  enabled = false;
  rerender();
  await act(() => client.invalidateQueries({ queryKey: key }));
  expect(result.current.taskLabels).toBeUndefined();
  expect(result.current.filterCount).toBe(0);
  expect(fetch).toHaveBeenCalledTimes(1);
});
