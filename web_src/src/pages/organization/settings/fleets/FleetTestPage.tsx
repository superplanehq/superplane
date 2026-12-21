import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { Link, MemoryRouter, Route, Routes, useParams } from "react-router";
import { PermissionsContext } from "@/contexts/permissionsContextState";
import { useOrganizationFleetAccess } from "@/hooks/useOrganizationFleetManagement";
import { OrganizationFleets, OrganizationFleetDetails } from "./OrganizationFleets";

function FleetNavigation() {
  const { organizationId = "" } = useParams();
  const access = useOrganizationFleetAccess(organizationId);
  return access.showNavigation ? <Link to={`/${organizationId}/fleets`}>Fleets navigation</Link> : null;
}

function CatalogRoute() {
  const { organizationId = "" } = useParams();
  return (
    <>
      <FleetNavigation />
      <OrganizationFleets key={organizationId} organizationId={organizationId} basePath={`/${organizationId}/fleets`} />
    </>
  );
}

export function FleetTestPage({
  path,
  organizationId,
  queryClient,
  writable,
}: {
  path: string;
  organizationId: string;
  queryClient: QueryClient;
  writable: boolean;
}) {
  return (
    <QueryClientProvider client={queryClient}>
      <PermissionsContext.Provider
        value={{
          permissions: [],
          isLoading: false,
          hasPermission: () => true,
          canAct: (_resource, action) => action === "read" || writable,
          browserNotificationPreferences: { enabled: false, showWhileViewing: true },
        }}
      >
        <MemoryRouter initialEntries={[path]}>
          <Link to="/org-2/fleets">Switch organization</Link>
          <Routes>
            <Route path="/:organizationId/fleets" element={<CatalogRoute />} />
            <Route
              path="/:organizationId/fleets/:fleetId"
              element={
                <OrganizationFleetDetails organizationId={organizationId} basePath={`/${organizationId}/fleets`} />
              }
            />
          </Routes>
        </MemoryRouter>
      </PermissionsContext.Provider>
    </QueryClientProvider>
  );
}
