import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "bun:test";

import { EMPTY_WORK_ORDER_FILTERS } from "./workOrderListModel";
import { useWorkOrderListState } from "./useWorkOrderListState";

describe("useWorkOrderListState", () => {
  beforeEach(() => {
    window.localStorage.clear();
  });

  afterEach(() => {
    window.localStorage.clear();
  });

  it("defaults to board layout, updated ordering, and all scope", () => {
    const { result } = renderHook(() => useWorkOrderListState("factory-1"));
    expect(result.current.layout).toBe("board");
    expect(result.current.ordering).toBe("updated");
    expect(result.current.scope).toBe("all");
    expect(result.current.filterCount).toBe(0);
    expect(result.current.search).toBe("");
    expect(result.current.searchOpen).toBe(false);
    expect(result.current.hasActiveFilters).toBe(false);
  });

  it("persists layout and ordering across mounts", () => {
    const first = renderHook(() => useWorkOrderListState("factory-1"));
    act(() => {
      first.result.current.setLayout("table");
      first.result.current.setOrdering("spend");
    });
    first.unmount();

    const second = renderHook(() => useWorkOrderListState("factory-1"));
    expect(second.result.current.layout).toBe("table");
    expect(second.result.current.ordering).toBe("spend");
  });

  it("persists scope across mounts for the same factory", () => {
    const first = renderHook(() => useWorkOrderListState("factory-1"));
    act(() => {
      first.result.current.setScope("my");
    });
    first.unmount();

    const second = renderHook(() => useWorkOrderListState("factory-1"));
    expect(second.result.current.scope).toBe("my");
  });

  it("persists filters across mounts for the same factory", () => {
    const first = renderHook(() => useWorkOrderListState("factory-1"));
    act(() => {
      first.result.current.toggleFilter("statuses", "running");
      first.result.current.toggleFilter("lineIds", "line-a");
      first.result.current.toggleFilter("sourceIds", "github-issues");
    });
    first.unmount();

    const second = renderHook(() => useWorkOrderListState("factory-1"));
    expect(second.result.current.filters.statuses).toEqual(["running"]);
    expect(second.result.current.filters.lineIds).toEqual(["line-a"]);
    expect(second.result.current.filters.sourceIds).toEqual(["github-issues"]);
  });

  it("search stays session-local (not persisted)", () => {
    const first = renderHook(() => useWorkOrderListState("factory-1"));
    act(() => {
      first.result.current.setSearch("refund");
    });
    first.unmount();

    const second = renderHook(() => useWorkOrderListState("factory-1"));
    expect(second.result.current.search).toBe("");
  });

  it("does not leak scope/filters between different factories", () => {
    const factoryOne = renderHook(() => useWorkOrderListState("factory-1"));
    act(() => {
      factoryOne.result.current.setScope("my");
      factoryOne.result.current.toggleFilter("statuses", "running");
    });
    factoryOne.unmount();

    const factoryTwo = renderHook(() => useWorkOrderListState("factory-2"));
    expect(factoryTwo.result.current.scope).toBe("all");
    expect(factoryTwo.result.current.filters).toEqual(EMPTY_WORK_ORDER_FILTERS);
    factoryTwo.unmount();

    const factoryOneAgain = renderHook(() => useWorkOrderListState("factory-1"));
    expect(factoryOneAgain.result.current.scope).toBe("my");
    expect(factoryOneAgain.result.current.filters.statuses).toEqual(["running"]);
  });

  it("re-reads scope/filters when factoryId changes without an unmount", () => {
    window.localStorage.setItem("sp:work-orders:scope:factory-2", "my");
    window.localStorage.setItem(
      "sp:work-orders:filters:factory-2",
      JSON.stringify({ statuses: ["completed"], lineIds: [], sourceIds: ["jira-issues"], assigneeIds: [] }),
    );

    const { result, rerender } = renderHook(({ factoryId }) => useWorkOrderListState(factoryId), {
      initialProps: { factoryId: "factory-1" },
    });
    act(() => {
      result.current.setScope("active");
      result.current.openSearch();
      result.current.setSearch("refund");
      result.current.setFilterMenuOpen(true);
    });
    expect(result.current.scope).toBe("active");

    rerender({ factoryId: "factory-2" });

    expect(result.current.scope).toBe("my");
    expect(result.current.filters.statuses).toEqual(["completed"]);
    expect(result.current.filters.sourceIds).toEqual(["jira-issues"]);
    // Session-local UI state is reset by the factory-change callback, which the
    // effect reaches through a ref; asserting all three guards that wiring.
    expect(result.current.search).toBe("");
    expect(result.current.searchOpen).toBe(false);
    expect(result.current.filterMenuOpen).toBe(false);
  });

  it("falls back to empty filters when storage holds malformed data", () => {
    window.localStorage.setItem("sp:work-orders:filters:factory-1", "not json");
    const malformed = renderHook(() => useWorkOrderListState("factory-1"));
    expect(malformed.result.current.filters).toEqual(EMPTY_WORK_ORDER_FILTERS);
    malformed.unmount();

    window.localStorage.setItem("sp:work-orders:filters:factory-1", JSON.stringify({ statuses: ["not-a-status"] }));
    const wrongShape = renderHook(() => useWorkOrderListState("factory-1"));
    expect(wrongShape.result.current.filters).toEqual(EMPTY_WORK_ORDER_FILTERS);
  });

  it("restores one source filter for MCP tasks created under both product names", () => {
    window.localStorage.setItem(
      "sp:work-orders:filters:factory-1",
      JSON.stringify({ sourceIds: ["mcp:Cursor", "mcp:Grok Build", "mcp:Team editor"] }),
    );
    const { result } = renderHook(() => useWorkOrderListState("factory-1"));
    expect(result.current.filters.sourceIds).toEqual(["mcp:Cursor", "mcp:Team editor"]);
  });

  it("loads filters stored before sourceIds existed", () => {
    window.localStorage.setItem(
      "sp:work-orders:filters:factory-1",
      JSON.stringify({ statuses: ["running"], lineIds: ["line-a"], assigneeIds: [] }),
    );
    const { result } = renderHook(() => useWorkOrderListState("factory-1"));
    expect(result.current.filters).toEqual({
      statuses: ["running"],
      labels: [],
      taskLabelIds: [],
      lineIds: ["line-a"],
      sourceIds: [],
      assigneeIds: [],
    });
  });

  it("loads filters stored before labels existed", () => {
    window.localStorage.setItem(
      "sp:work-orders:filters:factory-1",
      JSON.stringify({ statuses: ["waiting"], lineIds: [], sourceIds: [], assigneeIds: [] }),
    );
    const { result } = renderHook(() => useWorkOrderListState("factory-1"));
    expect(result.current.filters).toEqual({
      statuses: ["waiting"],
      labels: [],
      taskLabelIds: [],
      lineIds: [],
      sourceIds: [],
      assigneeIds: [],
    });
  });

  it("persists task labels independently of the existing pull request filters", () => {
    const first = renderHook(() => useWorkOrderListState("factory-1", true));
    act(() => {
      first.result.current.toggleFilter("labels", "review");
      first.result.current.toggleFilter("labels", "mergeable");
      first.result.current.toggleFilter("taskLabelIds", "security");
    });
    first.unmount();

    const second = renderHook((enabled: boolean) => useWorkOrderListState("factory-1", enabled), {
      initialProps: false,
    });
    expect(second.result.current.filters.labels).toEqual(["review", "mergeable"]);
    expect(second.result.current.filters.taskLabelIds).toEqual([]);
    act(() => second.result.current.resetView());
    expect(second.result.current.filterCount).toBe(0);
    second.rerender(true);
    expect(second.result.current.filters.taskLabelIds).toEqual(["security"]);
    expect(second.result.current.filters.labels).toEqual([]);
  });

  it("drops unknown label values from storage", () => {
    window.localStorage.setItem(
      "sp:work-orders:filters:factory-1",
      JSON.stringify({
        statuses: [],
        labels: ["review", "needs-attention"],
        lineIds: [],
        sourceIds: [],
        assigneeIds: [],
      }),
    );
    const { result } = renderHook(() => useWorkOrderListState("factory-1"));
    expect(result.current.filters.labels).toEqual(["review"]);
  });

  it("toggleFilter adds and removes values within one dimension", () => {
    const { result } = renderHook(() => useWorkOrderListState("factory-1"));
    act(() => {
      result.current.toggleFilter("statuses", "running");
      result.current.toggleFilter("statuses", "completed");
    });
    expect(result.current.filters.statuses).toEqual(["running", "completed"]);
    act(() => {
      result.current.toggleFilter("statuses", "running");
    });
    expect(result.current.filters.statuses).toEqual(["completed"]);
  });

  it("persists Rejected as a board filter and skips Canceled", () => {
    const { result } = renderHook(() => useWorkOrderListState("factory-1"));
    act(() => {
      result.current.toggleFilter("statuses", "rejected");
      result.current.toggleFilter("statuses", "cancelled");
    });
    expect(result.current.filters.statuses).toEqual(["rejected"]);
  });

  it("clearFilterDimension only clears the dimension it targets", () => {
    const { result } = renderHook(() => useWorkOrderListState("factory-1"));
    act(() => {
      result.current.toggleFilter("statuses", "running");
      result.current.toggleFilter("lineIds", "line-a");
    });
    expect(result.current.filterCount).toBe(2);
    act(() => {
      result.current.clearFilterDimension("statuses");
    });
    expect(result.current.filters.statuses).toEqual([]);
    expect(result.current.filters.lineIds).toEqual(["line-a"]);
  });

  it("closing search also clears the query", () => {
    const { result } = renderHook(() => useWorkOrderListState("factory-1"));
    act(() => {
      result.current.openSearch();
      result.current.setSearch("refund");
    });
    expect(result.current.searchOpen).toBe(true);
    act(() => {
      result.current.closeSearch();
    });
    expect(result.current.searchOpen).toBe(false);
    expect(result.current.search).toBe("");
  });

  it("resetView clears scope, filters, and search but keeps display preferences, and the reset sticks on reload", () => {
    const first = renderHook(() => useWorkOrderListState("factory-1"));
    act(() => {
      first.result.current.setLayout("list");
      first.result.current.setScope("my");
      first.result.current.toggleFilter("statuses", "running");
      first.result.current.setSearch("foo");
    });
    expect(first.result.current.hasActiveFilters).toBe(true);
    act(() => {
      first.result.current.resetView();
    });
    expect(first.result.current.hasActiveFilters).toBe(false);
    expect(first.result.current.layout).toBe("list");
    first.unmount();

    const second = renderHook(() => useWorkOrderListState("factory-1"));
    expect(second.result.current.scope).toBe("all");
    expect(second.result.current.filters).toEqual(EMPTY_WORK_ORDER_FILTERS);
    expect(second.result.current.layout).toBe("list");
  });
});
