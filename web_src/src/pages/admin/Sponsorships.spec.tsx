import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it, vi } from "bun:test";
import { MemoryRouter } from "react-router";
import { client } from "@/api-client/client.gen";
import { Sponsorships } from "./Sponsorships";

const previous = client.getConfig();
const endpoint = "/admin/api/sponsorships";
const plan = {
  id: "plan-1",
  name: "Community",
  category: "paid",
  visibility: "private",
  price_cents: 0,
  credit_amount_cents: 4250,
  credit_frequency: "billing_period",
  credit_expiration: "period_end",
};
const pending = { id: "s1", project: "Streams", planName: plan.name, months: 6, status: "pending" };
const active = {
  ...pending,
  id: "s2",
  project: "Graphs",
  status: "active",
  redeemedByEmail: "owner@example.com",
  organizationName: "Graph Works",
  organizationId: "org-2",
};

beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () =>
      Response.json([
        plan,
        { ...plan, id: "plan-2", name: "Card", require_payment_method: true },
        { ...plan, id: "plan-3", name: "Public", visibility: "public" },
        { ...plan, id: "plan-4", name: "Empty", credit_amount_cents: 0 },
      ]),
    ),
  );
});

afterEach(() => {
  client.setConfig({ ...previous, baseUrl: previous.baseUrl, fetch: previous.fetch });
  vi.unstubAllGlobals();
});

function renderPage(result: Response) {
  const writes: { path: string; body: unknown }[] = [];
  client.setConfig({
    baseUrl: "https://example.test",
    fetch: async (input: RequestInfo | URL) => {
      const request = input as Request;
      const path = new URL(request.url).pathname;
      if (request.method === "GET" && path === endpoint) {
        return Response.json(writes.length ? {} : { sponsorships: [pending, active] });
      }
      if (request.method !== "POST") return new Response(null, { status: 405 });
      writes.push({ path, body: await request.json() });
      return result;
    },
  });
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter>
        <Sponsorships />
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return { user: userEvent.setup(), writes };
}

it("directs the admin to set up a plan when no sponsorship is available", async () => {
  vi.stubGlobal("fetch", async () => Response.json([]));
  renderPage(Response.json({}));
  expect(await screen.findByRole("button", { name: "Create sponsorship" })).toBeDisabled();
  expect(screen.getByRole("link", { name: "private billing plan" })).toHaveAttribute("href", "/admin/billing-plans");
});

it("offers eligible plans and shows the secret link only after creation", async () => {
  const { user, writes } = renderPage(Response.json({ token: "secret-key" }));
  await user.click(await screen.findByRole("button", { name: "Create sponsorship" }));
  const form = within(screen.getByRole("dialog"));
  await user.type(form.getByRole("textbox", { name: "Project name" }), "Graphs");
  await user.tab();
  expect(form.getByRole("combobox", { name: "Billing plan" })).toHaveFocus();
  await user.keyboard("{ArrowDown}");
  await screen.findByRole("option", { name: /Community/ });
  expect(screen.getAllByRole("option")).toHaveLength(1);
  await user.keyboard("{Enter}");
  await user.click(form.getByRole("button", { name: "Create link" }));
  const link = `${window.location.origin}/invitations/sponsorship/redeem#secret-key`;
  expect(await screen.findByText(link)).toBeVisible();
  expect(writes).toEqual([{ path: endpoint, body: { project: "Graphs", planId: plan.id, months: 6 } }]);
  await user.click(screen.getByRole("button", { name: "Copy link" }));
  expect(await navigator.clipboard.readText()).toBe(link);
  await user.click(screen.getByRole("button", { name: "Done" }));
  expect(screen.queryByText(link)).not.toBeInTheDocument();
});

it("extends only an active sponsorship and keeps the form open on rejection", async () => {
  const { user, writes } = renderPage(Response.json({ message: "This sponsorship has expired." }, { status: 409 }));
  const row = within(await screen.findByRole("row", { name: /owner@example.com/ }));
  expect(row.getByRole("link", { name: "Graph Works" })).toHaveAttribute("href", "/admin/organizations/org-2");
  expect(within(screen.getByRole("row", { name: /Streams/ })).queryByRole("button", { name: "Extend" })).toBeNull();
  await user.click(row.getByRole("button", { name: "Extend" }));
  const form = within(screen.getByRole("dialog"));
  const amount = form.getByRole("spinbutton");
  await user.clear(amount);
  await user.type(amount, "3");
  await user.click(form.getByRole("button", { name: "Extend sponsorship" }));
  expect(await form.findByRole("alert")).toHaveTextContent("This sponsorship has expired.");
  expect(writes).toEqual([{ path: `${endpoint}/${active.id}/extend`, body: { months: 3 } }]);
});

it.each([
  ["Revoke", "Revoke link", pending.id],
  ["End", "End sponsorship", active.id],
])("requires confirmation for %s and refreshes the list", async (action, confirmation, id) => {
  const { user, writes } = renderPage(Response.json({}));
  await user.click(await screen.findByRole("button", { name: action }));
  expect(writes).toHaveLength(0);
  await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: confirmation }));
  await waitFor(() => expect(screen.queryByRole("button", { name: action })).not.toBeInTheDocument());
  expect(writes).toEqual([{ path: `${endpoint}/${id}/${action.toLowerCase()}`, body: {} }]);
});
