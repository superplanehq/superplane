import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "bun:test";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { client } from "@/api-client/client.gen";
import { organizationBillingQueryKey } from "@/hooks/useOrganizationBilling";
import { organizationKeys } from "@/hooks/useOrganizationData";
import { TeamUpgradeReturn } from "./TeamUpgradeReturn";
import { rememberTeamCheckout } from "./teamCheckoutReturn";

let plan: string;
const sync = vi.fn(async () => Response.json({ catalogKey: plan, polarSubscriptionStatus: "active" }));
vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ canAct: () => true }) }));

function Location() {
  const location = useLocation();
  return <output>{location.pathname + location.search}</output>;
}
beforeEach(() => {
  sessionStorage.clear();
  sync.mockClear();
  client.setConfig({ baseUrl: "http://localhost", fetch: sync });
  plan = "team";
});
it.each([
  { id: "checkout-a", active: "team", resume: true },
  { id: "checkout-b", active: "team", resume: false },
  { id: "checkout-a", active: "pay_as_you_go", resume: false },
])("resumes the originating action only for the confirmed session ($id, $active)", async ({ id, active, resume }) => {
  plan = active;
  const path = "/org-a/organization/members?team_action=members";
  const queryClient = new QueryClient();
  for (const org of ["org-id", "org-a"]) {
    queryClient.setQueryData(organizationBillingQueryKey(org), { catalogKey: "pay_as_you_go" });
    queryClient.setQueryData(organizationKeys.invitations(org), { seats: { memberLimit: 10 } });
  }
  rememberTeamCheckout("org-a", path, "team", "checkout-a");
  const entry = "/org-a/organization/billing?subscribed=1&checkout_id=" + id;
  render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[entry]}>
        <Routes>
          <Route
            path="/:organizationId/*"
            element={
              <>
                <TeamUpgradeReturn organizationId="org-id" />
                <Location />
              </>
            }
          />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  if (id === "checkout-a") await waitFor(() => expect(sync).toHaveBeenCalled());
  await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent(resume ? path : entry));
  if (resume) {
    for (const org of ["org-id", "org-a"]) {
      expect(queryClient.getQueryData(organizationBillingQueryKey(org))).toMatchObject({ catalogKey: "team" });
      expect(queryClient.getQueryState(organizationKeys.invitations(org))?.isInvalidated).toBe(true);
    }
  }
});
