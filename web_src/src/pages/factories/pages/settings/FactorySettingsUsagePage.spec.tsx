import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { TooltipProvider } from "@/ui/tooltip";
import { organizationBillingQueryKey } from "@/hooks/useOrganizationBilling";
import { REFUND_FACTORY } from "../../__fixtures__/factoryPageResponses";
import { FactorySettingsLayoutContext } from "./factorySettingsLayoutContext";
import { FactorySettingsUsagePage } from "./FactorySettingsUsagePage";

const mutateAsync = vi.fn();
let billingProductEnabled = true;
let budgetAccess: boolean | undefined;
vi.mock("@/contexts/useAccount", () => ({
  useAccount: () => ({ account: { billing_enabled: billingProductEnabled } }),
}));

vi.mock("@/hooks/usePageTitle", () => ({
  usePageTitle: vi.fn(),
}));

vi.mock("@/hooks/useBillingProductEnabled", () => ({
  useBillingProductEnabled: () => billingProductEnabled,
}));

vi.mock("@/hooks/useFactoryUsage", () => ({
  useFactoryUsage: () => ({ data: {}, isLoading: false, error: null }),
}));

vi.mock("@/hooks/useFactoryData", () => ({
  useUpdateFactory: () => ({
    mutateAsync,
    isPending: false,
  }),
}));

vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ canAct: () => true, isLoading: false }),
}));

vi.mock("@/lib/toast", () => ({
  showSuccessToast: vi.fn(),
  showErrorToast: vi.fn(),
}));

function renderPage(factory = REFUND_FACTORY, path = "/settings/usage") {
  const client = new QueryClient();
  client.setQueryData(organizationBillingQueryKey("org-1"), {
    billingEnabled: billingProductEnabled,
    catalogKey: "pay_as_you_go",
    occupiedSeats: 3,
    productFeatures: { budgets: budgetAccess },
    availablePlans: [
      {
        key: "team",
        name: "Team",
        checkoutAvailable: true,
        priceCents: "2000",
        perSeat: true,
        productFeatures: ["budgets"],
      },
    ],
  });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[path]}>
        <TooltipProvider>
          <FactorySettingsLayoutContext.Provider
            value={{ organizationId: "org-1", factoryId: factory.id ?? "", factory }}
          >
            <FactorySettingsUsagePage />
          </FactorySettingsLayoutContext.Provider>
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("FactorySettingsUsagePage hosted spend limit", () => {
  beforeEach(() => {
    mutateAsync.mockReset();
    mutateAsync.mockResolvedValue({});
    billingProductEnabled = true;
    budgetAccess = undefined;
  });

  it("offers a workspace budget upgrade while allowing an existing limit to be cleared", async () => {
    budgetAccess = false;
    renderPage({ ...REFUND_FACTORY, hostedSpendBudgetCents: "2500" });
    expect(screen.getByLabelText("Limit in USD")).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Change spend limit" }));
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    fireEvent.keyDown(document, { key: "Escape" });
    fireEvent.click(screen.getByLabelText("No limit"));
    expect(mutateAsync).toHaveBeenCalledWith({ hostedSpendBudgetCents: null });
  });

  it("reopens the budget editor after the subscription grants budget access", () => {
    budgetAccess = true;
    renderPage(REFUND_FACTORY, "/settings/usage?team_action=set-budget");
    expect(screen.getByLabelText("Limit in USD")).toBeEnabled();
    expect(mutateAsync).not.toHaveBeenCalled();
  });

  it("does not render the Save button while No limit is on", () => {
    renderPage();

    expect(screen.getByLabelText("No limit")).toBeChecked();
    expect(screen.queryByRole("button", { name: "Save hosted spend limit" })).not.toBeInTheDocument();
  });

  it("does not save a zero cap when No limit is turned off", async () => {
    const user = userEvent.setup();
    renderPage();

    await user.click(screen.getByLabelText("No limit"));

    const amount = screen.getByLabelText("Limit in USD");
    expect(amount).toHaveValue("");
    expect(screen.getByRole("button", { name: "Save hosted spend limit" })).toBeDisabled();

    await user.type(amount, "50");
    await user.click(screen.getByRole("button", { name: "Save hosted spend limit" }));

    expect(mutateAsync).toHaveBeenCalledWith({ hostedSpendBudgetCents: 5000 });
  });

  it("saves an existing limit without seeding zero", async () => {
    const user = userEvent.setup();
    renderPage({ ...REFUND_FACTORY, hostedSpendBudgetCents: "2500" });

    expect(screen.getByLabelText("Limit in USD")).toHaveValue("25.00");
    await user.click(screen.getByRole("button", { name: "Save hosted spend limit" }));
    expect(mutateAsync).toHaveBeenCalledWith({ hostedSpendBudgetCents: 2500 });
  });

  it("clears a saved limit when No limit is turned back on", async () => {
    const user = userEvent.setup();
    renderPage({ ...REFUND_FACTORY, hostedSpendBudgetCents: "2500" });

    await user.click(screen.getByLabelText("No limit"));

    expect(mutateAsync).toHaveBeenCalledWith({ hostedSpendBudgetCents: null });
    expect(screen.queryByRole("button", { name: "Save hosted spend limit" })).not.toBeInTheDocument();
  });

  it("hides the hosted spend limit when billing is off and still shows usage", () => {
    billingProductEnabled = false;
    renderPage();

    expect(screen.queryByText("Hosted spend limit")).not.toBeInTheDocument();
    expect(screen.getByText("Tokens · last 30 days")).toBeInTheDocument();
  });
});
