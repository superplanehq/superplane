import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import type * as ApiClientModule from "@/api-client";
import type { FactoriesFactoryStageRun } from "@/api-client";
import { PermissionsContext } from "@/contexts/permissionsContextState";
import type * as CanvasDataModule from "@/hooks/useCanvasData";
import type * as ComponentDataModule from "@/hooks/useComponentData";
import { unmockedSrc } from "@/test/unmockedModule";

import { TaskRunRows } from "./TaskRunRow";
import { TaskRunsLoadError } from "./TaskRunsLoadError";
import { TaskRunsProvider } from "./TaskRunsProvider";

const listStageRuns = vi.fn();
const reemitTriggerEvent = vi.fn();

vi.mock("@/api-client", () => ({
  ...unmockedSrc<typeof ApiClientModule>("api-client"),
  factoriesListFactoryStageRuns: (...args: unknown[]) => listStageRuns(...args),
  canvasesReemitTriggerEvent: (...args: unknown[]) => reemitTriggerEvent(...args),
}));
vi.mock("@/hooks/useCanvasData", () => ({
  ...unmockedSrc<typeof CanvasDataModule>("hooks/useCanvasData"),
  useCanvasVersion: () => ({ data: { spec: { nodes: [{ id: "deploy-preview", name: "Deploy preview" }] } } }),
}));
vi.mock("@/hooks/useComponentData", () => ({
  ...unmockedSrc<typeof ComponentDataModule>("hooks/useComponentData"),
  useComponent: () => ({ data: { label: "Run Codex Agent" } }),
}));

function stageRun(id: string, status: string, customName: string, minutesAgo: number): FactoriesFactoryStageRun {
  return {
    stageKey: "verify",
    automationName: "Preview deployment",
    trigger: "Webhook",
    status,
    workOrderId: "task-11",
    run: {
      id,
      canvasId: "preview-app",
      versionId: "preview-version",
      createdAt: new Date(Date.now() - minutesAgo * 60_000).toISOString(),
      rootEvent: { id: `${id}-event`, nodeId: "on-webhook", customName },
      executions:
        status === "failed"
          ? [
              {
                id: `${id}-execution`,
                nodeId: "deploy-preview",
                componentName: "runnerCodex",
                result: "RESULT_FAILED",
                resultMessage: "No preview URL was returned for deployment 202.",
              },
            ]
          : [],
    },
  };
}

const PASSED = stageRun("run-201", "completed", "Preview 201", 6);
const FAILED = stageRun("run-202", "failed", "Preview 202", 4);

function LocationProbe() {
  const location = useLocation();
  return <output data-testid="location">{location.search}</output>;
}

function renderRows({ orderId = "task-11", canRetry = true } = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const canReadCanvases = (resource: string, action: string) => resource === "canvases" && action === "read";
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={["/acme/workspaces/payments/task/11?tab=automations"]}>
        <PermissionsContext.Provider
          value={{
            permissions: [{ resource: "canvases", action: "read" }],
            isLoading: false,
            canAct: canReadCanvases,
            hasPermission: canReadCanvases,
            browserNotificationPreferences: { enabled: false, showWhileViewing: true },
          }}
        >
          <TaskRunsProvider
            organizationId="org-1"
            factoryId="factory-1"
            factoryKey="payments"
            orderId={orderId}
            orderNumber="11"
            phases={[]}
            canRetry={canRetry}
          >
            {(runs) => (
              <>
                <TaskRunsLoadError />
                <TaskRunRows runs={runs} variant="timeline" />
              </>
            )}
          </TaskRunsProvider>
        </PermissionsContext.Provider>
        <LocationProbe />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  listStageRuns.mockReset();
  reemitTriggerEvent.mockReset();
  listStageRuns.mockResolvedValue({ data: { runs: [FAILED, PASSED] } });
  reemitTriggerEvent.mockResolvedValue({ data: { eventId: "retry-event" } });
});

describe("task automation runs", () => {
  it("loads only this task's runs by default, oldest first", async () => {
    renderRows();

    const rows = await screen.findAllByTestId(/^task-run-row-/);
    expect(rows.map((row) => row.dataset.testid)).toEqual(["task-run-row-run-201", "task-run-row-run-202"]);
    expect(listStageRuns).toHaveBeenCalledWith(
      expect.objectContaining({
        path: { factoryId: "factory-1" },
        query: expect.objectContaining({ workOrderId: "task-11" }),
      }),
    );
  });

  it("keeps the first runs of a task that has more than one page of runs", async () => {
    listStageRuns.mockReset();
    listStageRuns
      .mockResolvedValueOnce({ data: { runs: [FAILED], nextCursor: "older" } })
      .mockResolvedValueOnce({ data: { runs: [PASSED] } });
    renderRows();

    expect(await screen.findByTestId("task-run-row-run-201")).toBeInTheDocument();
    expect(screen.getByTestId("task-run-row-run-202")).toBeInTheDocument();
    expect(listStageRuns).toHaveBeenLastCalledWith(
      expect.objectContaining({ query: expect.objectContaining({ cursor: "older" }) }),
    );
  });

  it("tells the person when the runs did not load and loads them again on retry", async () => {
    const user = userEvent.setup();
    listStageRuns.mockReset();
    listStageRuns.mockRejectedValueOnce(new Error("unavailable")).mockResolvedValue({ data: { runs: [PASSED] } });
    renderRows();

    const alert = await screen.findByRole("alert");
    await user.click(within(alert).getByRole("button", { name: "Retry" }));

    expect(await screen.findByTestId("task-run-row-run-201")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("opens the run summary over the task and keeps the task view", async () => {
    const user = userEvent.setup();
    renderRows();

    await user.click(await screen.findByTestId("task-run-row-run-201"));

    const params = new URLSearchParams(screen.getByTestId("location").textContent ?? "");
    expect(params.get("stageRun")).toBe("run-201");
    expect(params.get("tab")).toBe("automations");
  });

  it("shows the failed step in place and retries the run from its event", async () => {
    const user = userEvent.setup();
    renderRows();

    const row = await screen.findByTestId("task-run-row-run-202");
    expect(row).toHaveAttribute("aria-expanded", "false");
    await user.click(row);

    expect(row).toHaveAttribute("aria-expanded", "true");
    const failure = screen.getByRole("region", { name: "Preview deployment failed step" });
    expect(failure).toHaveTextContent("Deploy preview · Run Codex Agent");
    expect(failure).toHaveTextContent("No preview URL was returned for deployment 202.");
    expect(within(failure).getByRole("link", { name: /Full run details/ })).toHaveAttribute(
      "href",
      expect.stringContaining("run-202"),
    );

    await user.click(within(failure).getByRole("button", { name: "Retry run" }));

    await waitFor(() =>
      expect(reemitTriggerEvent).toHaveBeenCalledWith(
        expect.objectContaining({
          path: { canvasId: "preview-app", nodeId: "on-webhook", eventId: "run-202-event" },
        }),
      ),
    );
  });

  it("hides Retry from people who cannot update the task", async () => {
    const user = userEvent.setup();
    renderRows({ canRetry: false });

    await user.click(await screen.findByTestId("task-run-row-run-202"));

    expect(screen.getByRole("region", { name: "Preview deployment failed step" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Retry run" })).not.toBeInTheDocument();
  });

  it("does not offer Retry for a run attached to the task after it started", async () => {
    const user = userEvent.setup();
    listStageRuns.mockResolvedValue({ data: { runs: [{ ...FAILED, workOrderId: "" }] } });
    renderRows();

    await user.click(await screen.findByTestId("task-run-row-run-202"));

    expect(screen.getByRole("region", { name: "Preview deployment failed step" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Retry run" })).not.toBeInTheDocument();
  });

  it("does not load runs without a task ID", () => {
    renderRows({ orderId: "" });

    expect(listStageRuns).not.toHaveBeenCalled();
    expect(screen.queryByTestId("task-runs-timeline")).not.toBeInTheDocument();
  });
});
