import { QueryClient, QueryClientProvider, useQueryClient } from "@tanstack/react-query";
import { vi } from "bun:test";
import { useState } from "react";
import { MemoryRouter, Route, Routes, useLocation, useSearchParams } from "react-router";

import type { FactoriesFactory, OrganizationsDescribeOrganizationBillingResponse } from "@/api-client";
import { ThemeProvider } from "@/contexts/ThemeProvider";
import { canvasKeys } from "@/hooks/useCanvasData";
import { organizationBillingQueryKey } from "@/hooks/useOrganizationBilling";
import { TooltipProvider } from "@/ui/tooltip";

import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";
import { MobileTaskDetailPage } from "../mobile/MobileTaskDetailPage";
import { CursorSubscriptionAccessContext } from "../subscriptions/subscriptionActionContext";
import {
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_KEY,
  PRIMARY_FACTORY_ROUTE_SEGMENT,
  REFUND_LINE_HOTFIX_ID,
} from "./factoryPageResponses";

export function MobileTaskTestHarness({
  entry,
  factory,
  billing,
  cursorAccess,
  invalidCursorDefault,
}: {
  entry: string | { pathname: string; search?: string; state?: unknown };
  factory: FactoriesFactory;
  billing?: OrganizationsDescribeOrganizationBillingResponse;
  cursorAccess: boolean;
  invalidCursorDefault: boolean;
}) {
  const [client] = useState(() => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    if (billing) {
      queryClient.setQueryData(organizationBillingQueryKey("org-1"), billing);
    }
    const agent = invalidCursorDefault
      ? { component: "runnerCursor", configuration: { model: "excluded" } }
      : { component: "runnerOpenRouter", configuration: { model: "openai/gpt-6.1-sol", thinkingLevel: "high" } };
    for (const id of ["app-refund-implementer", "app-refund-verifier"]) {
      queryClient.setQueryData(canvasKeys.detail("org-1", id), { spec: { nodes: [agent] } });
    }
    return queryClient;
  });
  return (
    <QueryClientProvider client={client}>
      <ThemeProvider>
        <TooltipProvider>
          <MemoryRouter initialEntries={[entry]}>
            <FactoriesLayoutContext.Provider
              value={{
                organizationId: "org-1",
                factoryId: PRIMARY_FACTORY_ID,
                factoryKey: PRIMARY_FACTORY_KEY,
                routeSegment: PRIMARY_FACTORY_ROUTE_SEGMENT,
                factory,
                factories: [factory],
                openCreateWorkOrder: vi.fn(),
              }}
            >
              <CursorSubscriptionAccessContext.Provider value={{ enabled: cursorAccess }}>
                <TestLineSwitch />
                <TestDefaultsSave />
                <Routes>
                  <Route path="/org-1/workspaces/:factoryKey/task/:orderNumber" element={<MobileTaskDetailPage />} />
                  <Route path="/org-1/workspaces/:factoryKey" element={<LocationProbe />} />
                </Routes>
              </CursorSubscriptionAccessContext.Provider>
            </FactoriesLayoutContext.Provider>
          </MemoryRouter>
        </TooltipProvider>
      </ThemeProvider>
    </QueryClientProvider>
  );
}

function LocationProbe() {
  const location = useLocation();
  return <div data-testid="mobile-task-location">{`${location.pathname}${location.search}`}</div>;
}

function TestLineSwitch() {
  const [, setSearchParams] = useSearchParams();
  return (
    <button
      type="button"
      data-testid="mobile-task-test-line"
      onClick={() => setSearchParams({ lineId: REFUND_LINE_HOTFIX_ID })}
    >
      Switch test line
    </button>
  );
}

function TestDefaultsSave() {
  const client = useQueryClient();
  return (
    <button
      onClick={() =>
        client.setQueryData(canvasKeys.detail("org-1", "app-refund-implementer"), {
          spec: {
            nodes: [{ component: "runnerOpenRouter", configuration: { model: "saved-model", thinkingLevel: "low" } }],
          },
        })
      }
    >
      Save defaults
    </button>
  );
}
