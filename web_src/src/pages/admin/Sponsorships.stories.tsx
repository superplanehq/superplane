import type { Meta, StoryObj } from "@storybook/react-vite";
import { delay, http, HttpResponse } from "msw";
import { MemoryRouter } from "react-router";
import { Sponsorships } from "./Sponsorships";

const endpoint = "/admin/api/sponsorships";
const plan = {
  id: "plan",
  name: "Community",
  category: "paid",
  visibility: "private",
  price_cents: 0,
  credit_amount_cents: 4200,
  credit_frequency: "billing_period",
  credit_expiration: "period_end",
};
const pending = {
  project: "Streams",
  id: "streams",
  planName: plan.name,
  months: 6,
  creditAmountCents: "4200",
  createdAt: "2026-01-15T09:00:00Z",
  status: "pending",
};
const active = {
  ...pending,
  project: "Graphs",
  id: "graphs",
  status: "active",
  redeemedByEmail: "maintainer@example.com",
  organizationId: "graphs",
  organizationName: "Graph Works",
  redeemedAt: "2026-01-16T09:00:00Z",
  endsAt: "2026-07-16T09:00:00Z",
};

const meta = {
  title: "Admin/Sponsorships",
  component: Sponsorships,
  decorators: [
    (Story) => (
      <MemoryRouter>
        <Story />
      </MemoryRouter>
    ),
  ],
  parameters: {
    msw: {
      handlers: {
        catalog: http.get("/admin/api/billing-plans", () => HttpResponse.json([plan])),
        list: http.get(endpoint, () =>
          HttpResponse.json({
            sponsorships: [pending, active, { ...active, id: "other", project: "Network", status: "expired" }],
          }),
        ),
        create: http.post(endpoint, () => HttpResponse.json({ token: "example-link" })),
        update: http.post(`${endpoint}/:id/:action`, () =>
          HttpResponse.json({ message: "This sponsorship is unavailable." }, { status: 409 }),
        ),
      },
    },
  },
} satisfies Meta<typeof Sponsorships>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Populated: Story = {};
export const Empty: Story = {
  parameters: { msw: { handlers: { list: http.get(endpoint, () => HttpResponse.json({})) } } },
};
export const Loading: Story = {
  parameters: {
    msw: {
      handlers: {
        list: http.get(endpoint, async () => {
          await delay("infinite");
          return HttpResponse.json({});
        }),
      },
    },
  },
};
export const LoadFailure: Story = {
  parameters: { msw: { handlers: { list: http.get(endpoint, () => HttpResponse.json({}, { status: 503 })) } } },
};
