import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import { createMemoryRouter, RouterProvider, type InitialEntry } from "react-router";
import { FirstRunStartingCreditHost } from "./FirstRunStartingCreditHost";
import { OnboardingEntryPathProvider } from "./OnboardingEntryPathProvider";
import { withFirstRunQuery } from "./firstRunTestQuery";

const quote = vi.fn();
const purchase = vi.fn();
vi.mock("@/api-client", () => ({
  organizationsListHostedCreditProducts: async () => ({
    data: { billingEnabled: true, products: [{ id: "current-pack", amountCents: "3700" }] },
  }),
  organizationsCreatePaymentMethodSession: async () => ({
    data: { sessionToken: "sandbox-token", portalUrl: "https://sandbox.polar.sh" },
  }),
  organizationsQuoteHostedCreditCheckout: quote,
  organizationsCreateHostedCreditCheckout: purchase,
}));

const attempt = "74af7ae9-7e21-4f2a-b4bb-9b8eb2719070";
const entry = `/onboarding?attempt=${attempt}`;
const reviewed = { productId: "current-pack", creditAmountCents: "3700", expectedSubtotalCents: "3810" };
const confirmedParams = "&credit_product=current-pack&credit_amount=3700&credit_subtotal=3810";
function renderHost(
  step: "credit-card" | "credit-packs",
  active: boolean,
  location: InitialEntry = `${entry}&step=${step}`,
) {
  const goToScreen = vi.fn();
  const finishSetup = vi.fn(async () => {});
  const router = createMemoryRouter(
    [
      {
        path: "/onboarding",
        element: (
          <OnboardingEntryPathProvider path={entry}>
            <FirstRunStartingCreditHost
              organizationId="org-credit-test"
              onChoose={() => {}}
              chrome={{ stepIndex: 2 }}
              flow={{
                screen: step,
                busy: false,
                goToScreen,
                finishSetup,
                cardStep: {
                  available: true,
                  required: !active,
                  requiresAdmin: false,
                  subscriptionNeedsRecovery: false,
                  ready: true,
                  failed: false,
                  planActive: active,
                  activePlanKey: active ? "pay_as_you_go" : "none",
                  payAsYouGo: { key: "pay_as_you_go" },
                  hasPaymentMethod: active,
                  creditPurchaseAllowed: active,
                  refetch: async () => {},
                },
              }}
            />
          </OnboardingEntryPathProvider>
        ),
      },
    ],
    { initialEntries: [location] },
  );
  return { ...render(withFirstRunQuery(<RouterProvider router={router} />)), router, goToScreen, finishSetup };
}
function makeQuote(fee: number) {
  return {
    data: {
      creditAmountCents: "3700",
      processingFeeCents: String(fee),
      subtotalCents: String(3700 + fee),
      fixedFeeCents: String(fee),
      percentageFeeCents: "0",
      percentageFeeBps: 0,
      currency: "usd",
    },
  };
}

it("reviews a catalog pack before card setup and resumes the same purchase after reloading the card step", async () => {
  quote.mockReset().mockResolvedValue(makeQuote(110));
  purchase.mockReset().mockResolvedValue({ data: { checkoutUrl: "https://example.test/checkout" } });
  const assign = vi.spyOn(window.location, "assign").mockImplementation(() => {});
  try {
    const user = userEvent.setup();
    const first = renderHost("credit-packs", false);
    await user.click(await screen.findByRole("button", { name: "$37" }));
    await user.click(screen.getByRole("button", { name: "Review purchase" }));
    expect(await screen.findByText("$38.10")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Continue to card setup" }));
    expect(await screen.findByTitle("Secure card setup")).toBeInTheDocument();
    const cardLocation = first.router.state.location;
    expect(cardLocation.pathname + cardLocation.search).toBe(`${entry}&step=credit-packs`);
    expect(purchase).not.toHaveBeenCalled();
    first.unmount();
    const returned = renderHost("credit-packs", true, cardLocation);
    await user.click(await screen.findByTestId("first-run-card-continue"));
    await waitFor(() => expect(assign).toHaveBeenCalledWith("https://example.test/checkout"));
    expect(purchase).toHaveBeenCalledTimes(1);
    expect(purchase).toHaveBeenCalledWith(
      expect.objectContaining({ body: { ...reviewed, returnPath: `${entry}&step=complete` } }),
    );
    expect(returned.finishSetup).not.toHaveBeenCalled();
  } finally {
    assign.mockRestore();
  }
});

it("requires a new confirmation if the price changed after card setup", async () => {
  quote.mockReset().mockResolvedValue(makeQuote(200));
  purchase
    .mockReset()
    .mockRejectedValueOnce(new Error("The processing fee changed."))
    .mockResolvedValue({ data: { checkoutUrl: "https://example.test/checkout" } });
  const assign = vi.spyOn(window.location, "assign").mockImplementation(() => {});
  try {
    const user = userEvent.setup();
    const card = renderHost("credit-card", true, `${entry}&step=credit-card${confirmedParams}`);
    await user.click(await screen.findByTestId("first-run-card-continue"));
    await waitFor(() => expect(card.goToScreen).toHaveBeenCalledWith("credit-packs", reviewed));
    expect(assign).not.toHaveBeenCalled();
    card.unmount();
    renderHost("credit-packs", true, `${entry}&step=credit-packs${confirmedParams}`);
    expect(await screen.findByText("$39.00")).toBeInTheDocument();
    expect(purchase).toHaveBeenCalledTimes(1);
    await user.click(screen.getByRole("button", { name: "Continue to checkout" }));
    await waitFor(() => expect(assign).toHaveBeenCalledWith("https://example.test/checkout"));
    expect(purchase).toHaveBeenLastCalledWith(
      expect.objectContaining({
        body: { ...reviewed, expectedSubtotalCents: "3900", returnPath: `${entry}&step=complete` },
      }),
    );
  } finally {
    assign.mockRestore();
  }
});
