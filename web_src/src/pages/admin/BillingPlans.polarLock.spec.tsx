import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "bun:test";
import { MemoryRouter } from "react-router";
import { BillingPlans } from "./BillingPlans";

afterEach(() => vi.unstubAllGlobals());

async function editLinkedPlan(key: string, assigned: boolean) {
  const plan = {
    id: key + "-plan",
    updated_at: new Date().toISOString(),
    key,
    name: key,
    category: "paid",
    visibility: "private",
    require_payment_method: false,
    price_cents: 599,
    per_seat: true,
    polar_product_id: "polar-wrong",
    seat_limit: 10,
    parallel_task_limit: null,
    credit_amount_cents: 0,
    credit_frequency: "none",
    credit_expiration: "never",
    credit_validity_days: null,
    trial_credit_cents: 0,
    trial_length_days: 14,
    markup_bps: null,
    features: [],
  };
  const updates: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input) === "/admin/api/polar/products?kind=subscription") {
        return new Response(
          JSON.stringify([
            { id: "polar-wrong", name: "Wrong subscription" },
            { id: "polar-replacement", name: "Replacement subscription" },
          ]),
        );
      }
      if (init?.method === "PUT") {
        updates.push({ path: String(input), body: JSON.parse(String(init.body)) });
        return new Response("{}");
      }
      const listed = [{ ...plan, delete_disabled_reason: null, assigned }];
      return new Response(JSON.stringify(String(input).endsWith("feature-definitions") ? [] : listed));
    }),
  );
  const user = userEvent.setup();
  render(
    <MemoryRouter>
      <BillingPlans />
    </MemoryRouter>,
  );
  await user.click(await screen.findByRole("button", { name: "Edit " + key }));
  return { user, plan, updates };
}

it("keeps the synced price read-only while allowing an unused plan to change its Polar link", async () => {
  const { user, plan, updates } = await editLinkedPlan("unused", false);
  expect(screen.getByLabelText("Price (USD)", { exact: true })).toBeDisabled();
  expect(screen.getByRole("switch", { name: "Per seat" })).toBeEnabled();
  const product = screen.getByRole("combobox", { name: "Polar product" });
  await waitFor(() => expect(product).toBeEnabled());
  await user.click(product);
  await user.click(await screen.findByRole("option", { name: /Replacement subscription/ }));
  expect(screen.queryByRole("spinbutton", { name: "Price (USD)" })).not.toBeInTheDocument();
  expect(screen.getByText("SuperPlane gets the price from Polar when you save.")).toBeVisible();
  await user.click(product);
  await user.click(await screen.findByRole("option", { name: "No product" }));
  expect(screen.getByLabelText("Price (USD)", { exact: true })).toBeEnabled();
  // Happy DOM incorrectly rejects decimal steps, so submit the form directly.
  fireEvent.submit(screen.getByRole("button", { name: "Save plan" }).closest("form")!);
  await waitFor(() =>
    expect(updates).toEqual([
      { path: "/admin/api/billing-plans/unused-plan", body: { ...plan, polar_product_id: null } },
    ]),
  );
});

it.each([false, true])(
  "requests a Team price sync only when the assigned seat price changes: %s",
  async (changePrice) => {
    const { plan, updates } = await editLinkedPlan("team", true);
    expect(screen.getByRole("combobox", { name: "Polar product" })).toBeDisabled();
    expect(screen.getByRole("switch", { name: "Per seat" })).toBeDisabled();
    fireEvent.change(screen.getByRole("textbox", { name: "Name" }), { target: { value: "Renamed Team" } });
    if (changePrice) {
      fireEvent.change(screen.getByLabelText("Price (USD)", { exact: true }), { target: { value: "20" } });
    }
    fireEvent.submit(screen.getByRole("button", { name: "Save plan" }).closest("form")!);
    const expected = { ...plan, name: "Renamed Team" };
    await waitFor(() =>
      expect(updates).toEqual([
        {
          path: "/admin/api/billing-plans/team-plan",
          body: changePrice ? { ...expected, price_cents: 2000, sync_team_price_cents: 2000 } : expected,
        },
      ]),
    );
  },
);
