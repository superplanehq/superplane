import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from "react-router";

import type { FactoriesFactory } from "@/api-client";
import { ThemeProvider } from "@/contexts/ThemeProvider";
import { TooltipProvider } from "@/ui/tooltip";
import {
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_KEY,
  PRIMARY_FACTORY_ROUTE_SEGMENT,
  REFUND_FACTORY,
} from "../__fixtures__/factoryPageResponses";
import { factoryRouteSegment } from "../lib/factoryKeyResolution";
import { FactoriesLayoutContext } from "../layout/factoriesLayoutContext";
import { FactoryPreviewFlagsContext, type FactoryPreviewFlags } from "./factoryPreviewFlagsContext";
import { FactoryBoardIndex } from "./FactoryBoardIndex";

export function LocationProbe({ navigateTo }: { navigateTo?: string } = {}) {
  const location = useLocation();
  const navigate = useNavigate();
  return (
    <>
      <div data-testid="lines-test-location">{`${location.pathname}${location.search}`}</div>
      <button type="button" data-testid="lines-test-back" onClick={() => navigate(-1)}>
        Back
      </button>
      {navigateTo ? (
        <button type="button" data-testid="lines-test-navigate" onClick={() => navigate(navigateTo)}>
          Go
        </button>
      ) : null}
    </>
  );
}

export function LinesBoardSpecHarness({
  path = `/org-1/workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}`,
  openCreateWorkOrder = () => {},
  factory = REFUND_FACTORY,
  previewFlags = null,
  navigateTo,
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
}: {
  path?: string;
  openCreateWorkOrder?: () => void;
  factory?: FactoriesFactory;
  previewFlags?: FactoryPreviewFlags | null;
  navigateTo?: string;
  queryClient?: QueryClient;
}) {
  return (
    <QueryClientProvider client={queryClient}>
      <ThemeProvider>
        <TooltipProvider>
          <MemoryRouter initialEntries={[path]}>
            <FactoryPreviewFlagsContext.Provider value={previewFlags}>
              <FactoriesLayoutContext.Provider
                value={{
                  organizationId: "org-1",
                  factoryId: factory.id ?? PRIMARY_FACTORY_ID,
                  factoryKey: factory.key ?? PRIMARY_FACTORY_KEY,
                  routeSegment: factoryRouteSegment(factory) || PRIMARY_FACTORY_ROUTE_SEGMENT,
                  factory,
                  factories: [factory],
                  openCreateWorkOrder,
                }}
              >
                <Routes>
                  <Route path="/org-1/workspaces/:factoryKey" element={<FactoryBoardIndex />} />
                  <Route path="/org-1/workspaces/:factoryKey/settings/workspace/models" element={<h1>Models</h1>} />
                  <Route path="/org-1/workspaces/:factoryKey/line/edit" element={<div>Edit line</div>} />
                  <Route
                    path="/org-1/workspaces/:factoryKey/line/setup/comments"
                    element={<div data-testid="discussion-pr-feedback-setup">Comments setup page</div>}
                  />
                  <Route
                    path="/org-1/workspaces/:factoryKey/line/setup/checks"
                    element={<div data-testid="checks-pr-feedback-setup">Checks setup page</div>}
                  />
                  <Route
                    path="/org-1/workspaces/:factoryKey/line/setup/github"
                    element={<div data-testid="github-intake-setup">GitHub setup page</div>}
                  />
                  <Route
                    path="/org-1/workspaces/:factoryKey/line/setup/sentry"
                    element={<div data-testid="sentry-intake-setup">Sentry setup page</div>}
                  />
                  <Route
                    path="/org-1/workspaces/:factoryKey/line/setup/datadog"
                    element={<div data-testid="datadog-intake-setup">Datadog setup page</div>}
                  />
                  <Route
                    path="/org-1/workspaces/:factoryKey/line/setup/linear"
                    element={<div data-testid="linear-intake-setup">Linear setup page</div>}
                  />
                  <Route
                    path="/org-1/workspaces/:factoryKey/line/setup/dependabot"
                    element={<div data-testid="dependabot-intake-setup">Dependabot setup page</div>}
                  />
                  <Route
                    path="/org-1/workspaces/:factoryKey/line/setup/jira"
                    element={<div data-testid="jira-intake-setup">Jira setup page</div>}
                  />
                  <Route
                    path="/org-1/workspaces/:factoryKey/task/:orderNumber"
                    element={<FactoryBoardIndex taskDetail />}
                  />
                </Routes>
                <LocationProbe navigateTo={navigateTo} />
              </FactoriesLayoutContext.Provider>
            </FactoryPreviewFlagsContext.Provider>
          </MemoryRouter>
        </TooltipProvider>
      </ThemeProvider>
    </QueryClientProvider>
  );
}
