import { useId, useState } from "react";
import type { OrganizationsBillingPlanOption } from "@/api-client";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { checkoutSeatBounds } from "@/pages/factories/lib/billingPlans";
import { formatUsdCents } from "@/pages/factories/lib/workOrderUsage";

interface TeamUpgradeDialogProps {
  title: string;
  description: string;
  plan: OrganizationsBillingPlanOption;
  occupied: number;
  pending: number;
  minimumSeats: number;
  busy?: boolean;
  checkoutPending?: boolean;
  error?: string;
  onClose: () => void;
  onCheckout: (seats: number) => void;
  onCheckPrice?: () => void;
}

export function TeamUpgradeDialog({
  title,
  description,
  plan,
  occupied,
  pending,
  minimumSeats,
  busy,
  checkoutPending,
  error,
  onClose,
  onCheckout,
  onCheckPrice,
}: TeamUpgradeDialogProps) {
  const id = useId();
  const bounds = checkoutSeatBounds(occupied, pending, plan.seatMaximum);
  const minimum = Math.max(minimumSeats, bounds.minimum);
  const [quantity, setQuantity] = useState(() => String(Math.max(minimum, bounds.defaultSeats)));
  const seats = Number(quantity);
  const valid = Number.isSafeInteger(seats) && seats >= minimum && seats <= (plan.seatMaximum ?? Infinity);
  const price = Number(plan.priceCents);
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) onClose();
      }}
    >
      <DialogContent className="max-h-[90dvh] max-w-md overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="flex justify-between text-sm">
            <span>{plan.name}</span>
            <span className="font-medium">
              {plan.checkoutUnavailable ? "Price unavailable" : `${formatUsdCents(price).replace(/\.00$/, "")}/seat`}
            </span>
          </div>
          <div className="flex items-center justify-between gap-4">
            <Label htmlFor={id}>Seats</Label>
            <Input
              id={id}
              type="number"
              min={minimum}
              max={plan.seatMaximum}
              step={1}
              value={quantity}
              onChange={(e) => setQuantity(e.target.value)}
              disabled={busy}
              aria-invalid={!valid}
              className="w-24"
            />
          </div>
          {!valid && (
            <p role="alert" className="text-sm text-destructive">
              {plan.seatMaximum == null
                ? `Select at least ${minimum} seats.`
                : `Select between ${minimum} and ${plan.seatMaximum} seats.`}
            </p>
          )}
          <div className="flex items-center justify-between border-t pt-4">
            <span className="text-sm font-medium">Monthly subtotal</span>
            <strong className="text-xl tabular-nums">
              {valid && !plan.checkoutUnavailable ? formatUsdCents(seats * price) : "—"}
            </strong>
          </div>
          <p className="text-xs text-muted-foreground">Usage and taxes are additional.</p>
          {error && (
            <p role="alert" className="text-sm text-destructive">
              {error}
            </p>
          )}
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          {plan.checkoutUnavailable ? (
            <Button type="button" disabled={busy || checkoutPending || !onCheckPrice} onClick={onCheckPrice}>
              {busy ? "Checking price…" : `Check ${plan.name} price`}
            </Button>
          ) : (
            <Button type="button" disabled={!valid || busy || checkoutPending} onClick={() => onCheckout(seats)}>
              {busy ? "Opening checkout…" : "Continue to checkout"}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
