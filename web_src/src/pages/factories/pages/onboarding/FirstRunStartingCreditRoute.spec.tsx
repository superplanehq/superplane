import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "bun:test";
import { createMemoryRouter, RouterProvider } from "react-router";
import { billingState, defaultBillingState } from "./FirstRunSetup.chrome.spec.billing";
import { hostedVcsModel, pageModel } from "./FirstRunSetup.chrome.spec.fixtures";
import { renderSetup } from "./FirstRunSetup.chrome.spec.render";
import { githubState } from "./FirstRunSetup.chrome.spec.providers";
import { NavigableSetup } from "./firstRunSetupComponents.test-support";
import { withFirstRunQuery } from "./firstRunTestQuery";

const factory = { id: "factory-1", key: "PAY", name: "Payments", onboarding: { initial: true } };
vi.mock("../../layout/factoriesLayoutContext", () => ({
  useFactoriesLayout: () => ({
    organizationId: "org-1",
    factoryId: factory.id,
    routeSegment: "pay",
    factory,
    factories: [factory],
  }),
}));
vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ canAct: () => true, isLoading: false }) }));
vi.mock("@/contexts/useAccount", () => ({
  useAccount: () => ({
    account: { id: "account-1", available_signup_credit_cents: 1000 },
    refreshAccount: async () => {},
  }),
}));
vi.mock("@/hooks/useAccountOrganizations", () => ({ useAccountOrganizations: () => ({ data: [] }) }));
vi.mock("@/hooks/useBYOKAccess", () => ({
  useBYOKAccess: () => ({ ready: true, allowed: false, verify: async () => false }),
}));
const openCard = vi.fn(async () => ({ origin: "https://sandbox.polar.sh", token: "sandbox-token" }));
const activate = vi.fn(async () => {
  billingState.planActive = true;
  billingState.catalogKey = "pay_as_you_go";
  return false;
});
const verify = vi.fn(async () => false);
const checkout = vi.fn();
vi.mock("@/api-client", () => ({
  organizationsListHostedCreditProducts: async () => ({
    data: { billingEnabled: true, products: [{ id: "pack-25", amountCents: "2500" }] },
  }),
  organizationsQuoteHostedCreditCheckout: async () => ({
    data: {
      creditAmountCents: "2500",
      processingFeeCents: "100",
      fixedFeeCents: "100",
      percentageFeeCents: "0",
      percentageFeeBps: 0,
      subtotalCents: "2600",
      currency: "usd",
    },
  }),
  organizationsCreateHostedCreditCheckout: checkout,
}));
vi.mock("./onboardingCardPlan", () => ({
  createOnboardingCardSession: openCard,
  activateOnboardingPlan: activate,
  resumeOnboardingPlan: verify,
}));
beforeEach(() => {
  localStorage.clear();
  openCard.mockClear();
  activate.mockClear();
  verify.mockClear();
  checkout.mockClear();
  githubState.pending = false;
  githubState.linked = true;
  Object.assign(billingState, defaultBillingState, {
    enabled: true,
    availablePlans: [{ key: "pay_as_you_go", name: "Pay-as-you-go", seatMaximum: 10 }],
  });
});

it("takes the first workspace through repository and ticket setup before credits and the final card", async () => {
  const user = userEvent.setup();
  const model = pageModel({ openSection: "vcs" });
  const router = createMemoryRouter([{ path: "/onboarding", element: <NavigableSetup model={model} /> }], {
    initialEntries: ["/onboarding"],
  });
  render(withFirstRunQuery(<RouterProvider router={router} />));

  await user.click(await screen.findByRole("button", { name: "Get started" }));
  await user.click(within(screen.getByTestId("first-run-host-github")).getByRole("button"));
  await user.click(await screen.findByRole("button", { name: "Use acme" }));
  await user.click(screen.getByRole("option", { name: /acme\/api/ }));
  await user.click(screen.getByTestId("first-run-continue-to-tickets"));
  await user.click(await screen.findByRole("button", { name: /GitHub issues/ }));
  await user.click(screen.getByTestId("first-run-analyze-tickets"));

  const continueToCard = await screen.findByRole("button", { name: "Continue to card setup" });
  const heading = screen.getByRole("heading", { name: "Your first $10 is on us." });
  const balance = screen.getByRole("complementary", { name: "Credit balance preview" });
  const addCredits = screen.getByRole("button", { name: /Add more credits/ });
  const helper = screen.getByText(/You can buy more credits or upgrade your plan later/);
  const creditAddress = { pathname: "/onboarding", search: "?step=credits" };
  expect(router.state.location).toMatchObject(creditAddress);
  expect(model.saveIssues).toHaveBeenCalledWith("vcs");
  expect(screen.getByRole("navigation", { name: "Step 5 of 6" })).toBeInTheDocument();
  expect(openCard).not.toHaveBeenCalled();
  await user.click(continueToCard);
  expect(await screen.findByTitle("Secure card setup")).toBeInTheDocument();
  expect(router.state.location).toMatchObject(creditAddress);
  expect(heading.isSameNode(screen.getByRole("heading", { level: 1 }))).toBe(true);
  expect(balance.isSameNode(screen.getByRole("complementary", { name: "Credit balance preview" }))).toBe(true);
  expect(heading).toBeVisible();
  expect(balance).toBeVisible();
  for (const choice of [addCredits, continueToCard, helper]) expect(choice).not.toBeVisible();
  expect(screen.getByRole("navigation", { name: "Step 6 of 6" })).toBeInTheDocument();
  expect(openCard).toHaveBeenCalledTimes(1);
  expect(model.finish).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Back" }));
  expect(router.state.location).toMatchObject(creditAddress);
  expect(screen.queryByTitle("Secure card setup")).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Continue to card setup" })).toBeEnabled();
  expect(screen.getByRole("button", { name: /Add more credits/ })).toBeEnabled();
  expect(screen.getByText(/You can buy more credits or upgrade your plan later/)).toBeVisible();
  expect(screen.getByRole("navigation", { name: "Step 5 of 6" })).toBeInTheDocument();
});

it("starts an explicit welcome link at the original welcome screen", async () => {
  renderSetup(pageModel({ openSection: "vcs" }), "/onboarding?step=welcome");
  await userEvent.setup().click(await screen.findByRole("button", { name: "Get started" }));
  expect(await screen.findByTestId("first-run-host")).toBeInTheDocument();
  expect(openCard).not.toHaveBeenCalled();
});

it("resumes the required card step after the credit decision and remembers it on reload", async () => {
  const model = hostedVcsModel();
  const path = "/onboarding?step=card";
  const view = renderSetup(model, path);
  expect(await screen.findByRole("heading", { name: "Your first $10 is on us." })).toBeInTheDocument();
  expect(openCard).not.toHaveBeenCalled();
  await userEvent.setup().click(screen.getByRole("button", { name: "Continue to card setup" }));
  await waitFor(() => expect(openCard).toHaveBeenCalledTimes(1));
  view.unmount();
  billingState.hasPaymentMethod = true;
  renderSetup(model, path);
  await userEvent.setup().click(await screen.findByTestId("first-run-card-continue"));
  await waitFor(() => expect(model.finish).toHaveBeenCalledTimes(1));
  expect(activate).toHaveBeenCalledWith("org-1", "pay_as_you_go", expect.anything());
});

it.each(["credits", "card"])(
  "shows the last step when resuming %s with an active plan and saved card",
  async (step) => {
    Object.assign(billingState, { planActive: true, hasPaymentMethod: true, catalogKey: "pay_as_you_go" });
    const model = hostedVcsModel();
    renderSetup(model, `/onboarding?step=${step}`);
    expect(await screen.findByRole("navigation", { name: "Step 5 of 5" })).toBeInTheDocument();
    await userEvent.setup().click(screen.getByRole("button", { name: "Continue setup" }));
    await waitFor(() => expect(model.finish).toHaveBeenCalledTimes(1));
    expect(openCard).not.toHaveBeenCalled();
  },
);

it.each(["skip", "review"])("requires the card after choosing to %s additional credits", async (choice) => {
  const model = hostedVcsModel();
  renderSetup(model, "/onboarding?step=credits");
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: /Add more credits/ }));
  await user.click(await screen.findByRole("button", { name: "$25" }));
  expect(openCard).not.toHaveBeenCalled();
  if (choice === "review") {
    await user.click(screen.getByRole("button", { name: "Review purchase" }));
    const heading = screen.getByRole("heading", { name: "Review your purchase" });
    const balance = screen.getByRole("complementary", { name: "Credit balance preview" });
    await user.click(await screen.findByRole("button", { name: "Continue to card setup" }));
    expect(await screen.findByTitle("Secure card setup")).toBeInTheDocument();
    expect(heading.isSameNode(screen.getByRole("heading", { level: 1 }))).toBe(true);
    expect(balance.isSameNode(screen.getByRole("complementary", { name: "Credit balance preview" }))).toBe(true);
    expect(within(balance).getByText("$35")).toBeVisible();
    expect(within(balance).getByText("$25")).toBeVisible();
    expect(screen.getByText("$1.00")).toBeVisible();
    expect(screen.getByText("$26.00")).toBeVisible();
  } else {
    await user.click(screen.getByRole("button", { name: "Continue without buying credits" }));
    expect(await screen.findByTitle("Secure card setup")).toBeInTheDocument();
    const balance = screen.getByRole("complementary", { name: "Credit balance preview" });
    expect(within(balance).getByText("$0")).toBeVisible();
  }
  expect(model.finish).not.toHaveBeenCalled();
  expect(checkout).not.toHaveBeenCalled();
});

it.each([
  { step: "credit-packs", repo: null, issuesChoice: null, expectedScreen: "first-run-host" },
  { step: "credits", repo: "acme/api", issuesChoice: null, expectedScreen: "first-run-tickets" },
  { step: "credit-card", repo: "acme/api", issuesChoice: "jira", expectedScreen: "first-run-tickets" },
] as const)(
  "requires unfinished workspace setup before opening $step",
  async ({ step, repo, issuesChoice, expectedScreen }) => {
    const model = hostedVcsModel();
    model.setup = { ...model.setup, selectedRepo: repo, issuesChoice };
    renderSetup(model, `/onboarding?step=${step}`);
    expect(await screen.findByTestId(expectedScreen)).toBeInTheDocument();
    expect(openCard).not.toHaveBeenCalled();
    expect(model.finish).not.toHaveBeenCalled();
  },
);

it("finishes the workspace after returning from hosted credit checkout", async () => {
  Object.assign(billingState, { planActive: true, hasPaymentMethod: true, catalogKey: "pay_as_you_go" });
  const model = hostedVcsModel();
  const path = "/onboarding?step=complete&credit=added&checkout_id=checkout-1";
  const previous = window.location.href;
  window.history.replaceState({}, "", path);
  try {
    renderSetup(model, path);
    await waitFor(() => expect(model.finish).toHaveBeenCalledTimes(1));
    expect(openCard).not.toHaveBeenCalled();
    expect(checkout).not.toHaveBeenCalled();
  } finally {
    window.history.replaceState({}, "", previous);
  }
});

it("verifies a Polar card return before finishing even when this browser has no credit choice", async () => {
  const path = "/onboarding?step=card&card_setup=1&plan=pay_as_you_go";
  const previous = window.location.href;
  window.history.replaceState({}, "", path);
  try {
    const model = hostedVcsModel();
    renderSetup(model, path);
    await waitFor(() => expect(verify).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(model.finish).toHaveBeenCalledTimes(1));
    expect(openCard).not.toHaveBeenCalled();
  } finally {
    window.history.replaceState({}, "", previous);
  }
});
