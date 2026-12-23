import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";

import type { OrganizationsCreateHostedCreditCheckoutBody } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { clearHostedCreditGrantSnapshot } from "@/lib/hostedCredit";

import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import { FACTORIES_ORGANIZATION_ID, PRIMARY_FACTORY_ROUTE_SEGMENT } from "../../__fixtures__/factoryPageIds";
import { defaultFactoriesFixture, PRIMARY_FACTORY_KEY } from "../../__fixtures__/factoryPageResponses";
import {
  BUSINESS_ORGANIZATION_BILLING,
  PURCHASED_CREDIT_USAGE_REPORT,
  STORYBOOK_CUSTOM_CREDIT_PRODUCT,
  STORYBOOK_HOSTED_CREDIT_PRODUCTS,
} from "../../__fixtures__/usageReportFixtures";

vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({
    canAct: () => true,
    hasPermission: () => true,
    isLoading: false,
  }),
}));

describe("OrganizationSettingsBillingPage top-up", () => {
  beforeAll(() => {
    client.setConfig({ baseUrl: "http://localhost" });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    clearHostedCreditGrantSnapshot(FACTORIES_ORGANIZATION_ID);
  });

  it("opens Polar checkout for a single hosted credit pack", async () => {
    const assign = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign });
    const user = userEvent.setup();

    render(
      <FactoriesHarness
        pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/settings/organization/billing`}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          hostedCreditProducts: [STORYBOOK_HOSTED_CREDIT_PRODUCTS[0]],
          organizationBilling: BUSINESS_ORGANIZATION_BILLING,
          organizationWorkspaceUsage: {
            ...PURCHASED_CREDIT_USAGE_REPORT,
            billingEnabled: true,
            hasBillingCustomer: false,
          },
        }}
      />,
    );

    const balance = await screen.findByTestId("billing-credit-balance");
    await waitFor(() => {
      expect(within(balance).getByRole("button", { name: "Top up" })).toBeEnabled();
    });
    expect(within(balance).queryByRole("button", { name: "Buy more" })).not.toBeInTheDocument();
    expect(within(balance).queryByRole("button", { name: "$50" })).not.toBeInTheDocument();
    await user.click(within(balance).getByRole("button", { name: "Top up" }));
    const dialog = await screen.findByRole("dialog", { name: "Add hosted credit" });
    await user.click(within(dialog).getByRole("button", { name: "$50" }));
    const confirm = within(dialog).getByRole("button", { name: "Continue to checkout" });
    await waitFor(() => expect(confirm).toBeEnabled());
    expect(dialog).toHaveTextContent("$3.16");
    expect(dialog).toHaveTextContent("$53.16");
    expect(assign).not.toHaveBeenCalled();
    await user.click(confirm);

    await waitFor(() => expect(assign).toHaveBeenCalledWith("https://buy.polar.sh/polar_c_storybook"));
  }, 10000);

  it("returns from a custom hosted credit checkout to workspace Billing", async () => {
    const assign = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign });
    const user = userEvent.setup();
    const billingPathSuffix = `workspaces/${PRIMARY_FACTORY_ROUTE_SEGMENT}/settings/organization/billing`;
    const organizationWorkspaceUsage = {
      ...PURCHASED_CREDIT_USAGE_REPORT,
      billingEnabled: true,
      hasBillingCustomer: true,
    };

    const checkoutPage = render(
      <FactoriesHarness
        pathSuffix={`${billingPathSuffix}?section=hosted-credit`}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          hostedCreditProducts: [...STORYBOOK_HOSTED_CREDIT_PRODUCTS, STORYBOOK_CUSTOM_CREDIT_PRODUCT],
          organizationBilling: BUSINESS_ORGANIZATION_BILLING,
          organizationWorkspaceUsage,
        }}
      />,
    );

    const checkoutBodies: OrganizationsCreateHostedCreditCheckoutBody[] = [];
    const captureCheckout = async (request: Request) => {
      if (new URL(request.url).pathname.endsWith("/hosted-credit-checkout")) {
        checkoutBodies.push(await request.clone().json());
      }
      return request;
    };
    const balance = await screen.findByTestId("billing-credit-balance");
    await waitFor(() => {
      expect(within(balance).getByRole("button", { name: "Top up" })).toBeEnabled();
    });
    await user.click(within(balance).getByRole("button", { name: "Top up" }));
    const dialog = await screen.findByRole("dialog", { name: "Add hosted credit" });
    await user.click(within(dialog).getByRole("button", { name: "Custom" }));
    await user.type(within(dialog).getByRole("textbox", { name: "Credit amount in USD" }), "100");
    const confirm = within(dialog).getByRole("button", { name: "Continue to checkout" });
    await waitFor(() => expect(confirm).toBeEnabled());
    expect(dialog).toHaveTextContent("$100.00");
    expect(dialog).toHaveTextContent("$5.79");
    expect(dialog).toHaveTextContent("$105.79");
    expect(assign).not.toHaveBeenCalled();
    client.interceptors.request.use(captureCheckout);
    try {
      await user.click(confirm);
      await waitFor(() => expect(assign).toHaveBeenCalledWith("https://buy.polar.sh/polar_c_storybook"));
    } finally {
      client.interceptors.request.eject(captureCheckout);
    }

    expect(checkoutBodies).toEqual([
      {
        productId: "prod-custom",
        creditAmountCents: "10000",
        expectedSubtotalCents: "10579",
        returnPath: `/${FACTORIES_ORGANIZATION_ID}/${billingPathSuffix}`,
      },
    ]);

    checkoutPage.unmount();
    vi.unstubAllGlobals();
    const returnPathSuffix = checkoutBodies[0].returnPath!.slice(`/${FACTORIES_ORGANIZATION_ID}/`.length);
    render(
      <FactoriesHarness
        pathSuffix={`${returnPathSuffix}?credit=added&checkout_id=checkout-1`}
        factoriesFixture={{
          ...defaultFactoriesFixture,
          organizationBilling: BUSINESS_ORGANIZATION_BILLING,
          organizationWorkspaceUsage: {
            ...organizationWorkspaceUsage,
            grantTotalCents: "25000",
            purchasedCreditCents: "15000",
            remainingCreditCents: "24124",
          },
        }}
      />,
    );

    expect(await screen.findByText("Hosted credit was added.")).toBeVisible();
    expect(screen.getByRole("heading", { name: "Billing" })).toBeVisible();
    expect(screen.getByRole("navigation", { name: "Workspace" })).toBeVisible();
    const settingsSidebar = screen.getByTestId("factory-settings-sidebar");
    expect(within(settingsSidebar).getByRole("link", { name: "Billing" })).toBeVisible();
  }, 10000);
});
