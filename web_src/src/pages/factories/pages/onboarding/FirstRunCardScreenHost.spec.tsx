import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "bun:test";
import { FirstRunCardScreenHost } from "./FirstRunCardScreenHost";
import { billingState } from "./FirstRunSetup.chrome.spec.billing";
import { useOnboardingCardStep, type OnboardingCardStep } from "./useOnboardingCardStep";

vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ canAct: () => true, isLoading: false }),
}));

const openCardSetup = vi.fn(async (_org: string) => ({ token: "polar_cst_test", origin: "https://sandbox.polar.sh" }));
const activateOnboardingPlan = vi.fn(async (..._args: unknown[]) => false);
const resumeOnboardingPlan = vi.fn(async (..._args: unknown[]) => false);
vi.mock("./onboardingCardPlan", () => ({
  activateOnboardingPlan,
  createOnboardingCardSession: openCardSetup,
  resumeOnboardingPlan,
}));
const chrome = { stepIndex: 4, stepCount: 6 };
function cardStep(overrides: Partial<OnboardingCardStep> = {}): OnboardingCardStep {
  return {
    ready: true,
    failed: false,
    available: true,
    required: true,
    requiresAdmin: false,
    subscriptionNeedsRecovery: false,
    payAsYouGo: { key: "pay_as_you_go", name: "Pay-as-you-go" },
    planActive: false,
    hasPaymentMethod: false,
    refetch: vi.fn(async () => undefined),
    ...overrides,
  };
}
function renderHost(step: OnboardingCardStep) {
  const finishSetup = vi.fn(async () => {});
  const props = { organizationId: "org-1", flow: { busy: false, cardStep: step, finishSetup }, chrome };
  return { ...render(<FirstRunCardScreenHost {...props} />), props, finishSetup };
}

async function getCardFrameForMessages() {
  // Flush the session update and the form's message listener before sending a message.
  await act(async () => {});
  const frame = screen.getByTitle<HTMLIFrameElement>("Secure card setup");
  // Happy DOM blocks external iframe loads. Use a local document to give the frame a window.
  frame.srcdoc = "";
  expect(frame.contentWindow).not.toBeNull();
  return frame;
}

beforeEach(() => {
  window.history.replaceState({}, "", "/org-1/setup?step=card");
  openCardSetup.mockReset().mockResolvedValue({ token: "polar_cst_test", origin: "https://sandbox.polar.sh" });
  activateOnboardingPlan.mockReset().mockResolvedValue(false);
  resumeOnboardingPlan.mockReset().mockResolvedValue(false);
});

it("opens card setup for Pay-as-you-go even when Team is available", async () => {
  billingState.enabled = true;
  billingState.availablePlans = [
    { key: "pay_as_you_go", name: "Pay-as-you-go", seatMaximum: 10 },
    { key: "team", name: "Team", priceCents: "2000", perSeat: true, subscriptionRequired: true },
  ];
  function CatalogCardScreen() {
    const step = useOnboardingCardStep("org-1");
    return (
      <FirstRunCardScreenHost
        organizationId="org-1"
        flow={{ busy: false, cardStep: step, finishSetup: async () => {} }}
        chrome={chrome}
      />
    );
  }
  render(<CatalogCardScreen />);

  expect(await screen.findByTitle("Secure card setup")).toBeInTheDocument();
  expect(screen.queryByRole("radio")).not.toBeInTheDocument();
  expect(screen.getByText(/up to 10 members/i)).toBeInTheDocument();
  expect(activateOnboardingPlan).not.toHaveBeenCalled();
});

it("activates a saved-card plan and finishes without opening Polar", async () => {
  const { finishSetup } = renderHost(cardStep({ hasPaymentMethod: true }));
  await userEvent.setup().click(screen.getByTestId("first-run-card-continue"));
  await waitFor(() => expect(finishSetup).toHaveBeenCalledTimes(1));
  expect(activateOnboardingPlan).toHaveBeenCalledWith("org-1", "pay_as_you_go", expect.any(Object));
  expect(openCardSetup).not.toHaveBeenCalled();
});

it("automatically verifies the Polar return once before finishing", async () => {
  window.history.replaceState({}, "", "/org-1/setup?step=card&plan=pay_as_you_go&card_setup=1");
  let resolve!: (checkout: boolean) => void;
  resumeOnboardingPlan.mockImplementation(
    () =>
      new Promise<boolean>((done) => {
        resolve = done;
      }),
  );
  const { finishSetup, rerender, props } = renderHost(cardStep());
  expect(screen.getByRole("heading", { name: "Finishing setup…" })).toBeInTheDocument();
  expect(screen.queryByRole("radio")).not.toBeInTheDocument();
  expect(finishSetup).not.toHaveBeenCalled();
  rerender(<FirstRunCardScreenHost {...props} />);
  expect(resumeOnboardingPlan).toHaveBeenCalledTimes(1);
  await act(async () => resolve(false));
  await waitFor(() => expect(finishSetup).toHaveBeenCalledTimes(1));
});

it("waits for billing before resuming and preserves Starter across the return", async () => {
  window.history.replaceState({}, "", "/org-1/setup?step=card&plan=starter&card_setup=1&subscribed=1");
  const { rerender, props, finishSetup } = renderHost(cardStep({ ready: false }));
  expect(resumeOnboardingPlan).not.toHaveBeenCalled();
  rerender(<FirstRunCardScreenHost {...props} flow={{ ...props.flow, cardStep: cardStep() }} />);
  await waitFor(() => expect(finishSetup).toHaveBeenCalledTimes(1));
  expect(resumeOnboardingPlan).toHaveBeenCalledWith(
    "org-1",
    "starter",
    "/org-1/setup?step=card&plan=starter&card_setup=1",
    true,
  );
});

it("offers a retry after a failed return without automatic retry loops", async () => {
  window.history.replaceState({}, "", "/org-1/setup?step=card&plan=starter&subscribed=1");
  resumeOnboardingPlan.mockRejectedValueOnce(new Error("Subscription is not active yet."));
  const { finishSetup } = renderHost(cardStep());
  expect(await screen.findByRole("alert")).toHaveTextContent("Subscription is not active yet.");
  expect(finishSetup).not.toHaveBeenCalled();
  expect(resumeOnboardingPlan).toHaveBeenCalledTimes(1);
  await userEvent.setup().click(screen.getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(finishSetup).toHaveBeenCalledTimes(1));
});

it("keeps plan activation errors retryable", async () => {
  activateOnboardingPlan.mockRejectedValue(new Error("Could not select this plan."));
  renderHost(cardStep({ hasPaymentMethod: true }));
  await userEvent.setup().click(screen.getByTestId("first-run-card-continue"));
  expect(await screen.findByRole("alert")).toHaveTextContent("Could not select this plan.");
  expect(screen.getByTestId("first-run-card-continue")).toBeEnabled();
});

it("embeds the sandbox card form and verifies a trusted success before finishing", async () => {
  const { finishSetup } = renderHost(cardStep());
  const frame = await getCardFrameForMessages();
  expect(new URL(frame.src).origin).toBe("https://sandbox.polar.sh");
  expect(screen.queryByRole("radio")).not.toBeInTheDocument();
  const success = { type: "POLAR_PAYMENT_METHOD", event: "success", paymentMethodId: "pm_test" };
  await act(async () => {
    window.dispatchEvent(
      new MessageEvent("message", { data: success, origin: "https://evil.example", source: frame.contentWindow }),
    );
    window.dispatchEvent(
      new MessageEvent("message", { data: success, origin: "https://sandbox.polar.sh", source: window }),
    );
  });
  expect(resumeOnboardingPlan).not.toHaveBeenCalled();
  await act(async () => {
    window.dispatchEvent(
      new MessageEvent("message", { data: success, origin: "https://sandbox.polar.sh", source: frame.contentWindow }),
    );
  });
  await waitFor(() => expect(finishSetup).toHaveBeenCalledTimes(1));
  expect(resumeOnboardingPlan).toHaveBeenCalledWith("org-1", "pay_as_you_go", expect.any(String), false);
});

it("offers a new card session when the embedded form rejects an expired session", async () => {
  const { finishSetup } = renderHost(cardStep());
  const frame = await getCardFrameForMessages();
  await act(async () => {
    window.dispatchEvent(
      new MessageEvent("message", {
        origin: "https://sandbox.polar.sh",
        source: frame.contentWindow,
        data: { type: "POLAR_PAYMENT_METHOD", event: "error", code: "unauthorized" },
      }),
    );
  });
  expect(screen.getByRole("alert")).toHaveTextContent("Could not save your card");
  expect(finishSetup).not.toHaveBeenCalled();
  openCardSetup.mockResolvedValueOnce({ token: "polar_cst_refreshed", origin: "https://sandbox.polar.sh" });
  await userEvent.setup().click(screen.getByRole("button", { name: "Try again" }));
  await waitFor(() =>
    expect((screen.getByTitle("Secure card setup") as HTMLIFrameElement).src).toContain("polar_cst_refreshed"),
  );
});

it("keeps inline card submission on the current page and returns to the reviewed purchase", async () => {
  const initial = "/onboarding?attempt=original&step=credit-packs";
  window.history.replaceState({}, "", initial);
  const onBusyChange = vi.fn();
  const finishSetup = vi.fn(async () => {});
  const reviewedPurchase = { productId: "pack-test", creditAmountCents: "3700", expectedSubtotalCents: "3810" };
  render(
    <FirstRunCardScreenHost
      inline
      onBusyChange={onBusyChange}
      organizationId="org-1"
      chrome={chrome}
      flow={{ busy: false, cardStep: cardStep({ welcomeCreditCents: 1000 }), finishSetup, reviewedPurchase }}
    />,
  );
  const frame = await getCardFrameForMessages();
  expect(screen.queryByRole("heading")).not.toBeInTheDocument();
  expect(screen.queryByText("$10 in signup credit")).not.toBeInTheDocument();
  const send = (event: string) =>
    act(async () => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: "https://sandbox.polar.sh",
          source: frame.contentWindow,
          data: { type: "POLAR_PAYMENT_METHOD", event, paymentMethodId: "pm_test" },
        }),
      );
    });
  await send("confirmed");
  expect(onBusyChange).toHaveBeenLastCalledWith(true);
  await send("error");
  expect(onBusyChange).toHaveBeenLastCalledWith(false);
  await send("success");
  await waitFor(() => expect(finishSetup).toHaveBeenCalledTimes(1));
  expect(window.location.pathname + window.location.search).toBe(initial);
  const returnPath = new URL(String(resumeOnboardingPlan.mock.lastCall?.[2]), window.location.origin);
  expect(Object.fromEntries(returnPath.searchParams)).toEqual({
    attempt: "original",
    step: "credit-card",
    plan: "pay_as_you_go",
    card_setup: "1",
    credit_product: "pack-test",
    credit_amount: "3700",
    credit_subtotal: "3810",
  });
});

it("only advertises signup credit when this organization has the full amount", () => {
  const balances = { welcomeCreditCents: 1000 };
  const { rerender, props } = renderHost(cardStep({ ...balances, hasPaymentMethod: true }));
  expect(screen.getByText("$10 in signup credit")).toBeInTheDocument();
  for (const amount of [undefined, 0, 999]) {
    const balance = { welcomeCreditCents: amount };
    rerender(
      <FirstRunCardScreenHost
        {...props}
        organizationId="another-org"
        flow={{ ...props.flow, cardStep: cardStep({ ...balance, hasPaymentMethod: true }) }}
      />,
    );
    expect(screen.queryByText("$10 in signup credit")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled();
  }
});

it("opens card setup for an active subscription without starting another checkout", async () => {
  window.history.replaceState({}, "", "/org-1/setup?step=card");
  const { finishSetup } = renderHost(cardStep({ planActive: true, activePlanKey: "starter", hasPaymentMethod: false }));
  expect(await screen.findByTitle("Secure card setup")).toBeInTheDocument();
  expect(openCardSetup).toHaveBeenCalledTimes(1);
  expect(activateOnboardingPlan).not.toHaveBeenCalled();
  expect(finishSetup).not.toHaveBeenCalled();
});

it("shows plan details and opens the onboarding payment form for CLI setup", async () => {
  window.history.replaceState({}, "", "/cli/workspace-onboarding/request-1");
  const step = cardStep({ welcomeCreditCents: 1000 });
  const finishSetup = vi.fn(async () => {});
  render(
    <FirstRunCardScreenHost
      chrome={chrome}
      organizationId="org-1"
      flow={{ busy: false, cardStep: step, finishSetup }}
    />,
  );
  const frame = await getCardFrameForMessages();
  expect(new URL(frame.src).searchParams.get("theme")).toBe("dark");
  expect(screen.getByText(/pay-as-you-go/i)).toBeVisible();
  expect(screen.getByText(/signup credit/i)).toBeVisible();
  await act(async () => {
    window.dispatchEvent(
      new MessageEvent("message", {
        origin: "https://sandbox.polar.sh",
        source: frame.contentWindow,
        data: { type: "POLAR_PAYMENT_METHOD", event: "success", paymentMethodId: "pm_test" },
      }),
    );
  });
  await waitFor(() => expect(finishSetup).toHaveBeenCalledTimes(1));
  const path = new URL(String(resumeOnboardingPlan.mock.lastCall?.[2]), window.location.origin);
  expect(path.pathname).toBe("/cli/workspace-onboarding/request-1");
  expect(path.searchParams.get("card_setup")).toBe("1");
});

it("allows a billing lookup retry after a CLI checkout return", async () => {
  window.history.replaceState({}, "", "/cli/workspace-onboarding/request-1?plan=starter&subscribed=1");
  const step = cardStep({ ready: false, failed: true });
  const finishSetup = vi.fn(async () => {});
  render(
    <FirstRunCardScreenHost
      chrome={chrome}
      organizationId="org-1"
      flow={{ busy: false, cardStep: step, finishSetup }}
    />,
  );
  await userEvent.setup().click(screen.getByRole("button", { name: "Try again" }));
  expect(step.refetch).toHaveBeenCalledTimes(1);
  expect(finishSetup).not.toHaveBeenCalled();
});
