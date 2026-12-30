import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it, vi } from "bun:test";
import { MemoryRouter } from "react-router";
import { RedeemSponsorship } from "./RedeemSponsorship";

const preview = vi.fn();
const redeem = vi.fn();
vi.mock("@/api-client", () => ({
  organizationsPreviewSponsorship: preview,
  organizationsRedeemSponsorship: redeem,
}));

const organization = { id: "org-1", name: "Example", slug: "example" };
const offer = { planName: "Community", creditAmountCents: "4250", months: 3 };
const token = "example-secret";

beforeEach(() => {
  sessionStorage.setItem("superplaneSponsorshipToken", token);
  preview.mockReset().mockResolvedValue({ data: { ...offer, organizations: [organization] } });
  redeem.mockReset().mockResolvedValue({ data: {} });
});

afterEach(() => {
  sessionStorage.clear();
  vi.unstubAllGlobals();
});

function renderOffer() {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter initialEntries={["/invitations/sponsorship/redeem"]}>
        <RedeemSponsorship />
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return userEvent.setup();
}

it("shows the monthly offer after login and requires confirmation for the selected organization", async () => {
  const user = renderOffer();
  const activate = await screen.findByRole("button", { name: "Activate sponsorship" });
  expect(preview).toHaveBeenCalledWith(expect.objectContaining({ body: { token } }));
  expect(screen.getByText(/\$42.50/)).toBeVisible();
  expect(screen.getByText(/3 months/)).toBeVisible();
  expect(activate).toBeDisabled();
  await user.click(screen.getByRole("combobox", { name: "Organization" }));
  await user.click(screen.getByRole("option", { name: "Example" }));
  expect(redeem).not.toHaveBeenCalled();
  await user.click(activate);
  expect(await screen.findByRole("link", { name: "Open organization" })).toHaveAttribute("href", "/example");
  expect(redeem).toHaveBeenCalledWith(
    expect.objectContaining({
      headers: { "x-organization-id": "org-1" },
      path: { id: "org-1" },
      body: { token },
    }),
  );
  expect(sessionStorage.getItem("superplaneSponsorshipToken")).toBeNull();
});

it("creates an organization before activation and retries a failed redemption without creating another", async () => {
  preview.mockResolvedValue({ data: offer });
  const create = vi.fn(async () => Response.json({ id: "new-id", slug: "new-org" }));
  vi.stubGlobal("fetch", create);
  redeem.mockRejectedValueOnce({ message: "Try again." });
  const user = renderOffer();
  await user.type(await screen.findByRole("textbox", { name: "Organization name" }), "New Org");
  await user.click(screen.getByRole("button", { name: "Create organization" }));
  const activate = await screen.findByRole("button", { name: "Activate sponsorship" });
  expect(create).toHaveBeenCalledWith(
    "/organizations",
    expect.objectContaining({ method: "POST", body: JSON.stringify({ name: "New Org" }) }),
  );
  expect(redeem).not.toHaveBeenCalled();
  await user.click(activate);
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(sessionStorage.getItem("superplaneSponsorshipToken")).toBe(token);
  await user.click(activate);
  expect(await screen.findByRole("link", { name: "Open organization" })).toHaveAttribute("href", "/new-org");
  expect(create).toHaveBeenCalledTimes(1);
  expect(redeem).toHaveBeenLastCalledWith(expect.objectContaining({ path: { id: "new-id" }, body: { token } }));
});

it("does not offer organization creation or activation for an unavailable link", async () => {
  preview.mockRejectedValue({ message: "Link revoked." });
  renderOffer();
  expect(await screen.findByRole("alert")).toHaveTextContent("Link revoked.");
  expect(screen.queryByRole("button", { name: /create organization|activate sponsorship/i })).toBeNull();
});
