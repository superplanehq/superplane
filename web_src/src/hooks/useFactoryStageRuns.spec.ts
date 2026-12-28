import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook } from "@testing-library/react";
import { expect, it, vi } from "bun:test";
import { createElement, type ReactNode } from "react";

const { factoriesDescribeFactoryStageRun } = vi.hoisted(() => ({ factoriesDescribeFactoryStageRun: vi.fn() }));

vi.mock("@/api-client", () => ({
  factoriesDescribeFactoryStageRun,
  factoriesListFactoryStageRuns: vi.fn(),
  factoriesListFactoryStageRunSummaries: vi.fn(),
}));

it("refreshes an active exact run without a WebSocket and stops after failure", async () => {
  const { useFactoryStageRun } = await import("./useFactoryStageRuns");
  factoriesDescribeFactoryStageRun
    .mockResolvedValueOnce({ data: { run: { status: "running" } } })
    .mockResolvedValue({ data: { run: { status: "failed" } } });
  const client = new QueryClient();
  vi.useFakeTimers();
  const { result, unmount } = renderHook(() => useFactoryStageRun("org", "workspace", "run", true), {
    wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
  });
  try {
    await act(async () => {});
    act(() => vi.advanceTimersByTime(1));
    expect(result.current.data?.status).toBe("running");

    await act(async () => {
      vi.advanceTimersByTime(3000);
    });
    act(() => vi.advanceTimersByTime(1));
    expect(result.current.data?.status).toBe("failed");

    await vi.advanceTimersByTimeAsync(6000);
    expect(factoriesDescribeFactoryStageRun).toHaveBeenCalledTimes(2);
  } finally {
    unmount();
    client.clear();
    vi.useRealTimers();
  }
});
