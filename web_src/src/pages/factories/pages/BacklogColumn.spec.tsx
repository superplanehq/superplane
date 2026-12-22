import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";

import type { ColumnAutomation } from "../lib/columnAutomations";
import type { WorkOrderCardContext } from "../workOrders/WorkOrderCard";
import { BacklogColumn, type BacklogColumnProps } from "./BacklogColumn";

const runAutomation = vi.fn();

vi.mock("@/hooks/useFactoryCustomAutomationData", () => ({
  useRunFactoryCustomAutomation: () => ({ mutateAsync: runAutomation, isPending: false }),
}));

vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ canAct: () => true }),
}));

vi.mock("@/hooks/useFactoryIntakeData", () => ({
  useFactoryIntakes: () => ({ data: [] }),
  useRefreshBacklog: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

const AUTOMATION: ColumnAutomation = {
  id: "eslint",
  kind: "custom-verification",
  name: "ESLint tasks",
  trigger: "On schedule",
  action: "Run automation",
  iconSrc: "",
  iconAlt: "Automation",
  health: "healthy",
  runningCount: 0,
  catalogId: "custom",
  canvasId: "canvas-1",
  canRunNow: true,
};

function LocationProbe() {
  const location = useLocation();
  return <div data-testid="url">{`${location.pathname}${location.search}`}</div>;
}

function renderColumn(factoryKey = "newws", paging?: BacklogColumnProps["paging"]) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={["/org-1/workspaces/newws"]}>
        <Routes>
          <Route
            path="/org-1/workspaces/newws"
            element={
              <>
                <BacklogColumn
                  organizationId="org-1"
                  factoryId="factory-1"
                  factoryKey={factoryKey}
                  lineId="line-1"
                  orders={[]}
                  title="Backlog"
                  size={null}
                  settingsOpen={false}
                  onOpenSettings={() => undefined}
                  onCloseSettings={() => undefined}
                  onSaveSettings={() => undefined}
                  colorId={null}
                  onColorChange={() => undefined}
                  canCreateWorkOrder={false}
                  canRename={false}
                  onRename={() => undefined}
                  onCreateWorkOrder={() => undefined}
                  workOrderCardContext={{ organizationId: "org-1", factoryKey: "newws" } as WorkOrderCardContext}
                  onOpenWorkOrder={() => undefined}
                  automations={[AUTOMATION]}
                  automationRowCount={1}
                  paging={paging}
                />
                <LocationProbe />
              </>
            }
          />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

it("lets users retry an empty first-run Backlog without a cursor", async () => {
  const retry = vi.fn();
  renderColumn("AO", { hasMore: false, isLoading: false, canRetryFromStart: true, onLoadMore: retry });

  await userEvent.click(screen.getByRole("button", { name: "Load more tasks" }));
  expect(retry).toHaveBeenCalledTimes(1);
});

describe("BacklogColumn schedule start", () => {
  beforeEach(() => {
    runAutomation.mockReset();
  });

  it("stays on the board after the start request returns", async () => {
    const user = userEvent.setup();
    let resolveRun: (value: { runId: string }) => void = () => undefined;
    runAutomation.mockReturnValue(
      new Promise((resolve) => {
        resolveRun = resolve;
      }),
    );
    renderColumn();

    const runButton = screen.getByRole("button", { name: "Run ESLint tasks" });
    await user.click(runButton);
    expect(runButton).toBeDisabled();
    expect(screen.getByTestId("url")).not.toHaveTextContent("automationRun=");

    await act(async () => {
      resolveRun({ runId: "run-42" });
    });

    expect(screen.getByRole("button", { name: "Run ESLint tasks" })).toBeEnabled();
    expect(screen.getByTestId("url")).not.toHaveTextContent("automationRun=");
    expect(runAutomation).toHaveBeenCalledWith({ automationId: "canvas-1", workOrderId: "" });
  });

  it("stays on the board when the start request fails", async () => {
    const user = userEvent.setup();
    runAutomation.mockRejectedValue(new Error("SuperPlane could not start the automation."));
    renderColumn();

    await user.click(screen.getByRole("button", { name: "Run ESLint tasks" }));

    expect(screen.getByTestId("url")).not.toHaveTextContent("automationRun=");
    expect(screen.getByTestId("url")).not.toHaveTextContent("customAutomation=");
  });
});
