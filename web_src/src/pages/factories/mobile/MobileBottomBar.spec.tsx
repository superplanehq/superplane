import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Outlet, Route, Routes, useLocation } from "react-router";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { ThemeProvider } from "@/contexts/ThemeProvider";
import { TooltipProvider } from "@/ui/tooltip";

import {
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_KEY,
  PRIMARY_FACTORY_ROUTE_SEGMENT,
  REFUND_FACTORY,
  REFUND_LINE_HOTFIX_ID,
} from "../__fixtures__/factoryPageResponses";
import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";
import { factorySettingsPath, factoryVelocityPath } from "../lib/factoryPagePaths";
import { MobileBottomBar } from "./MobileBottomBar";

let metricsEnabled = false;
let canReadTasks = true;
vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({
    isLoading: false,
    hasPermission: (resource: string, action: string) =>
      resource !== "work_orders" || action !== "read" || canReadTasks,
  }),
}));

vi.mock("@/hooks/useExperimentalFeature", () => ({
  useExperimentalFeature: () => ({ has: (id: string) => metricsEnabled && id === "factory_metrics" }),
}));

vi.mock("@/contexts/useAccount", () => ({
  useAccount: () => ({ account: { id: "account-1", name: "Ada" } }),
}));

vi.mock("@/hooks/useOrganizationData", () => ({
  useOrganization: () => ({ data: { metadata: { name: "Acme" } } }),
}));

function LocationProbe() {
  const location = useLocation();
  return <div data-testid="mobile-test-location">{`${location.pathname}${location.search}`}</div>;
}

function renderBar(initialPath: string) {
  return render(
    <ThemeProvider>
      <TooltipProvider>
        <MemoryRouter initialEntries={[initialPath]}>
          <FactoriesLayoutContext.Provider
            value={{
              organizationId: "org-1",
              factoryId: PRIMARY_FACTORY_ID,
              factoryKey: PRIMARY_FACTORY_KEY,
              routeSegment: PRIMARY_FACTORY_ROUTE_SEGMENT,
              factory: REFUND_FACTORY,
              factories: [REFUND_FACTORY],
              openCreateWorkOrder: vi.fn(),
            }}
          >
            <Routes>
              <Route
                path="/org-1/workspaces/:factoryKey/*"
                element={
                  <>
                    <MobileBottomBar />
                    <Outlet />
                  </>
                }
              >
                <Route path="*" element={<LocationProbe />} />
              </Route>
            </Routes>
          </FactoriesLayoutContext.Provider>
        </MemoryRouter>
      </TooltipProvider>
    </ThemeProvider>,
  );
}

describe("MobileBottomBar", () => {
  beforeEach(() => {
    metricsEnabled = false;
    canReadTasks = true;
    window.localStorage.clear();
  });

  it("opens Metrics in the current workspace when enabled", async () => {
    metricsEnabled = true;
    const user = userEvent.setup();
    renderBar(factoryVelocityPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT));
    const metrics = screen.getByRole("link", { name: "Metrics" });
    await user.click(metrics);
    expect(screen.getByTestId("mobile-test-location")).toHaveTextContent(
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/metrics`,
    );
    expect(metrics).toHaveAttribute("aria-current", "page");
  });

  it("hides Metrics when the member cannot read tasks", () => {
    metricsEnabled = true;
    canReadTasks = false;
    renderBar(factoryVelocityPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT));
    expect(screen.getByRole("link", { name: "Velocity" })).toBeVisible();
    expect(screen.queryByRole("link", { name: "Metrics" })).not.toBeInTheDocument();
  });

  it("keeps the current line when Board is opened again", async () => {
    const user = userEvent.setup();
    const hotfixBoard = `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`;
    renderBar(hotfixBoard);
    expect(screen.queryByRole("link", { name: "Metrics" })).not.toBeInTheDocument();

    expect(screen.getByTestId("mobile-tab-board")).toHaveAttribute("href", hotfixBoard);

    await user.click(screen.getByTestId("mobile-tab-velocity"));

    expect(screen.getByTestId("mobile-test-location")).toHaveTextContent(
      factoryVelocityPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT),
    );
    expect(screen.getByTestId("mobile-tab-board")).toHaveAttribute("href", hotfixBoard);
  });

  it("opens the line from a task URL", () => {
    renderBar(`/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/task/42?lineId=${REFUND_LINE_HOTFIX_ID}`);

    expect(screen.getByTestId("mobile-tab-board")).toHaveAttribute(
      "href",
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`,
    );
  });

  it("opens the first line when no line has been opened yet", () => {
    renderBar(factoryVelocityPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT));

    expect(screen.getByTestId("mobile-tab-board")).toHaveAttribute(
      "href",
      `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`,
    );
  });

  it("opens More and stays active on settings pages", () => {
    const settingsIndex = factorySettingsPath("org-1", PRIMARY_FACTORY_ROUTE_SEGMENT);
    renderBar(`${settingsIndex}/organization/members`);

    const settingsTab = screen.getByRole("link", { name: "More" });
    expect(settingsTab).toHaveAttribute("href", `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/more`);
    expect(screen.queryByTestId("factories-sidebar-user-menu-trigger")).not.toBeInTheDocument();
    expect(settingsTab).toHaveAttribute("aria-current", "page");
    expect(screen.getByTestId("mobile-tab-velocity")).not.toHaveAttribute("aria-current");
  });
});
