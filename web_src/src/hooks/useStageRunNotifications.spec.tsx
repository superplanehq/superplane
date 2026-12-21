import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import type { ReactElement } from "react";
import { useStageRunNotifications } from "./useStageRunNotifications";
import { trackStageRunStart } from "@/pages/factories/lib/stageRunTracking";

const describeRun = vi.fn();
const success = vi.fn();
vi.mock("@/api-client", () => ({
  factoriesDescribeFactoryStageRun: describeRun,
  factoriesListFactoryStageRunSummaries: vi.fn(),
  factoriesListFactoryStageRuns: vi.fn(),
}));
vi.mock("sonner", () => ({ toast: { custom: success, dismiss: vi.fn() } }));

beforeEach(() => {
  window.sessionStorage.clear();
  describeRun.mockReset();
  success.mockReset();
});

function Observer({ openTask }: { openTask: () => void }) {
  useStageRunNotifications("org", "factory", { openTask, openRun: () => {}, onStart: () => {} });
  return null;
}

describe("manual run completion notifications", () => {
  it("notifies a run that finishes before its first read, once across remounts", async () => {
    const task = { id: "created-task", title: "Fix imports", number: "42" };
    describeRun.mockResolvedValue({
      data: {
        run: {
          automationName: "ESLint",
          stageName: "Backlog",
          status: "completed",
          run: { id: "fast-run", state: "STATE_FINISHED" },
          createdTasks: [task],
        },
      },
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const openTask = vi.fn();
    const view = render(
      <QueryClientProvider client={client}>
        <Observer openTask={openTask} />
      </QueryClientProvider>,
    );
    act(() => trackStageRunStart("org", "factory", { runId: "fast-run", stageKey: "backlog" }));
    await waitFor(() => expect(success).toHaveBeenCalledTimes(1));
    const renderToast = success.mock.calls[0][0] as (id: string) => ReactElement;
    const notice = render(renderToast("toast"));
    expect(notice.getByRole("status")).toHaveTextContent("Created a task in Backlog");
    fireEvent.click(notice.getByRole("button", { name: "Open task" }));
    expect(openTask).toHaveBeenCalledWith(task);
    notice.unmount();
    view.unmount();
    render(
      <QueryClientProvider client={client}>
        <Observer openTask={openTask} />
      </QueryClientProvider>,
    );
    await act(async () => {
      await client.invalidateQueries({ queryKey: ["factory-stage-runs"] });
    });
    expect(success).toHaveBeenCalledTimes(1);
  });
});
