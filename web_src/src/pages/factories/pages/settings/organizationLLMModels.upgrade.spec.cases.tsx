import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "bun:test";
import { renderPage } from "./organizationLLMModels.spec.render";

export function providerBilling(keysIncluded: boolean) {
  return {
    billingEnabled: true,
    catalogKey: "pay_as_you_go",
    occupiedSeats: 3,
    productFeatures: { byo_key: keysIncluded },
    availablePlans: [
      {
        key: "team",
        name: "Team",
        perSeat: true,
        priceCents: "2000",
        checkoutAvailable: true,
        productFeatures: ["byo_key"],
      },
    ],
  };
}

export function providerUpgradeCases(restrict: (rollout: boolean) => void) {
  it.each([true, false])(
    "offers provider checkout only when the rollout allows keys after upgrade (rollout=%s)",
    async (rollout) => {
      restrict(rollout);
      renderPage("AGENT_HARNESS_SUPERPLANE");
      const user = userEvent.setup();
      await user.click(screen.getByRole("button", { name: "Change model source" }));
      const offer = screen.queryByRole("button", { name: "Connect your API key with Team" });
      if (!rollout) {
        expect(offer).toBeNull();
        return;
      }
      expect(offer).toBeVisible();
      await user.click(offer!);
      expect(screen.getByRole("spinbutton", { name: "Seats" })).toHaveValue(3);
    },
  );
}
