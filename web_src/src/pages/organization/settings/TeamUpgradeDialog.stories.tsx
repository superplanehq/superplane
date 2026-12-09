import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { TeamUpgradeDialog } from "./TeamUpgradeDialog";

const meta = {
  title: "Organization/Settings/Team upgrade dialog",
  component: TeamUpgradeDialog,
  args: {
    title: "Invite another member with Team",
    description: "Choose enough seats for your current members, pending invitations, and the new member.",
    plan: { key: "team", name: "Team", perSeat: true, priceCents: "2000", seatMaximum: 50 },
    occupied: 9,
    pending: 1,
    minimumSeats: 11,
    busy: false,
    error: undefined,
    onClose: () => console.log("Close Team checkout"),
    onCheckout: (seats) => console.log("Continue to Team checkout", { seats }),
  },
  render: function TeamCheckoutPreview(args) {
    const [open, setOpen] = useState(true);
    const [error, setError] = useState(args.error);
    if (!open) {
      return <Button onClick={() => setOpen(true)}>Upgrade to Team</Button>;
    }
    return (
      <TeamUpgradeDialog
        {...args}
        error={error}
        onClose={() => {
          args.onClose();
          setOpen(false);
        }}
        onCheckout={(seats) => {
          args.onCheckout(seats);
          setError(undefined);
          setOpen(false);
        }}
      />
    );
  },
} satisfies Meta<typeof TeamUpgradeDialog>;

export default meta;
type Story = StoryObj<typeof meta>;

export const ChooseSeats: Story = {};
export const InsufficientSeatsAvailable: Story = { args: { plan: { ...meta.args.plan, seatMaximum: 10 } } };
export const OpeningCheckout: Story = { args: { busy: true } };
export const CheckoutError: Story = { args: { error: "Could not open Team checkout. Try again." } };
