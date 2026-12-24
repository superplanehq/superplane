import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, expect, it, vi } from "bun:test";
import { MemoryRouter } from "react-router";
import type { OrganizationsBillingPlanOption } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { InvitationCapacityNotice } from "./OrganizationInvitations";
import { useOrganizationInvitationManager } from "./useOrganizationInvitationManager";

let canManageBilling = true;
let team: OrganizationsBillingPlanOption;
const checkout = vi.fn(async (_request: Request) =>
  Response.json({ message: "Checkout is unavailable." }, { status: 503 }),
);

vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({
    canAct: (resource: string) => resource !== "org" || canManageBilling,
    isLoading: false,
  }),
}));
vi.mock("@/hooks/useOrganizationBilling", () => ({
  useOrganizationBilling: (organizationId?: string) => ({
    data: organizationId
      ? {
          billingEnabled: true,
          occupiedSeats: 10,
          pendingInvitationSeats: 0,
          catalogKey: "pay_as_you_go",
          availablePlans: [team],
        }
      : undefined,
    refetch: async () => undefined,
  }),
}));
vi.mock("@/hooks/useOrganizationInvitations", () => ({
  useOrganizationInvitations: () => ({
    isSuccess: true,
    data: { seats: { perSeat: false, memberLimit: "10", occupied: "10" } },
  }),
  useCreateOrganizationInvitation: () => ({}),
  useResendOrganizationInvitation: () => ({}),
  useCancelOrganizationInvitation: () => ({}),
}));

function CapacityNotice() {
  const manager = useOrganizationInvitationManager("org-1");
  return <InvitationCapacityNotice organizationId="org-1" manager={manager} />;
}

function renderCapacityNotice(path = "/") {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter initialEntries={[path]}>
        <CapacityNotice />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  canManageBilling = true;
  team = { key: "team", name: "Team", priceCents: "2000", perSeat: true, checkoutAvailable: true };
  checkout.mockClear();
  client.setConfig({
    baseUrl: "http://localhost",
    fetch: (input, init) => checkout(input instanceof Request ? input : new Request(input, init)),
  });
});

it("includes a seat for the eleventh member and returns checkout to the invitation", async () => {
  renderCapacityNotice("/org-1/organization/members?tab=members");
  fireEvent.click(screen.getByRole("button", { name: "Review Team seats" }));
  expect(screen.getByRole("spinbutton", { name: "Seats" })).toHaveValue(11);
  expect(screen.getByText("$220.00")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "Continue to checkout" }));
  await waitFor(() => expect(checkout).toHaveBeenCalledTimes(1));
  expect(await checkout.mock.calls[0]![0].json()).toEqual({
    planKey: "team",
    seats: 11,
    expectedPriceCents: "2000",
    returnPath: "/org-1/organization/members?tab=members&team_action=members",
  });
  expect(await screen.findByRole("alert")).toBeVisible();
  await waitFor(() => expect(screen.getByRole("button", { name: "Continue to checkout" })).toBeEnabled());
});

it("uses the catalog price for the unit price and the monthly subtotal", () => {
  team.priceCents = "1850";
  renderCapacityNotice();
  fireEvent.click(screen.getByRole("button", { name: "Review Team seats" }));
  expect(screen.getByText("$18.50/seat")).toBeVisible();
  expect(screen.getByText("$203.50")).toBeVisible();
});

it("gives an inviter without billing permission a way to request the upgrade", () => {
  canManageBilling = false;
  renderCapacityNotice();
  expect(screen.getByText(/ask a billing manager/i)).toBeVisible();
  expect(screen.queryByRole("button", { name: "Review Team seats" })).toBeNull();
});

it.each([{ checkoutAvailable: false }, { seatMaximum: 10 }, { priceCents: "0" }])(
  "preserves capacity guidance when no suitable Team checkout exists",
  (overrides) => {
    Object.assign(team, overrides);
    renderCapacityNotice();
    expect(screen.getByRole("status")).toHaveTextContent("contact a site admin");
    expect(screen.queryByRole("button", { name: "Review Team seats" })).toBeNull();
  },
);
