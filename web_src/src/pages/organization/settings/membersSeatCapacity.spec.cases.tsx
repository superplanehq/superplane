import { fireEvent, screen, waitFor } from "@testing-library/react";
import { expect, it } from "bun:test";
import type {
  OrganizationsDescribeOrganizationBillingResponse,
  OrganizationsInvitationSeatSummary,
} from "@/api-client";

function staleSeatBilling(maximum: number) {
  return {
    billingEnabled: true,
    catalogKey: "pay_as_you_go",
    occupiedSeats: 9,
    pendingInvitationSeats: 1,
    availablePlans: [
      { key: "team", name: "Team", perSeat: true, priceCents: "2000", checkoutAvailable: true, seatMaximum: maximum },
    ],
  };
}

export const capacityNotice = () => screen.queryByRole("status", { name: "Invitation capacity" });

export function memberSeatCapacityCases(
  renderWithCapacity: (
    seats: OrganizationsInvitationSeatSummary,
    billing?: OrganizationsDescribeOrganizationBillingResponse,
  ) => void,
) {
  it.each([12, 13])("uses the invitation count when billing still shows fewer seats (maximum %s)", async (maximum) => {
    renderWithCapacity(
      { perSeat: false, memberLimit: "10", occupied: "10", pendingInvitations: "2" },
      staleSeatBilling(maximum),
    );
    await screen.findByRole("status", { name: "Invitation capacity" });
    const invite = screen.getByRole("button", { name: "Invite member" });
    if (maximum === 12) {
      expect(invite).toBeDisabled();
      expect(screen.queryByRole("button", { name: "Review Team seats" })).toBeNull();
      return;
    }
    expect(invite).toBeEnabled();
    fireEvent.click(invite);
    fireEvent.click(await screen.findByRole("button", { name: "Review Team seats" }));
    const seats = screen.getByRole("spinbutton", { name: "Seats" });
    expect(seats).toHaveValue(13);
    expect(screen.getByText("$260.00")).toBeVisible();
    fireEvent.change(seats, { target: { value: "12" } });
    expect(screen.getByRole("button", { name: "Continue to checkout" })).toBeDisabled();
  });
  it("shows no capacity notice and keeps inviting open when billing is off", async () => {
    renderWithCapacity({ perSeat: false, occupied: "1" });
    expect(await screen.findByText("1 member")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole("button", { name: "Invite member" })).toBeEnabled());
    expect(capacityNotice()).not.toBeInTheDocument();
  });
}
