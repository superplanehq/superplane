import type { Meta, StoryObj } from "@storybook/react-vite";
import { delay, http, HttpResponse } from "msw";
import { RedeemSponsorship } from "./RedeemSponsorship";

const preview = "/api/v1/sponsorships/preview";
const organization = { id: "org-1", name: "River Tools", slug: "river-tools" };
const offer = { planName: "Community", months: 6, creditAmountCents: "4200" };

const meta = {
  title: "Auth/Redeem sponsorship",
  component: RedeemSponsorship,
  parameters: { layout: "fullscreen" },
  beforeEach() {
    const key = "superplaneSponsorshipToken";
    sessionStorage.setItem(key, "storybook");
    return () => sessionStorage.removeItem(key);
  },
} satisfies Meta<typeof RedeemSponsorship>;
export default meta;
type Story = StoryObj<typeof meta>;

function redemption(organizations: (typeof organization)[]): Story {
  return {
    parameters: {
      msw: {
        handlers: [
          http.post(preview, () => HttpResponse.json({ ...offer, organizations })),
          http.post("/organizations", () => HttpResponse.json({ id: "org-2", slug: "new-org" })),
          http.post("/api/v1/organizations/:id/sponsorships/redeem", () => HttpResponse.json({})),
        ],
      },
    },
  };
}

export const ExistingOrganization = redemption([organization]);
export const NewOrganization = redemption([]);
export const Unavailable: Story = {
  parameters: {
    msw: {
      handlers: [
        http.post(preview, () => HttpResponse.json({ message: "This link is no longer valid." }, { status: 404 })),
      ],
    },
  },
};
export const Loading: Story = {
  parameters: {
    msw: {
      handlers: [
        http.post(preview, async () => {
          await delay("infinite");
        }),
      ],
    },
  },
};
