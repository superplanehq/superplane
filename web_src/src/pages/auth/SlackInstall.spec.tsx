import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "bun:test";
import { MemoryRouter } from "react-router";

import { SlackInstall } from "./SlackInstall";

const requests = vi.hoisted(() => ({ create: vi.fn() }));

vi.mock("@/hooks/useAccountOrganizations", () => ({
  useAccountOrganizations: () => ({
    data: [
      { id: "engineering-id", slug: "engineering", name: "Engineering" },
      { id: "support-id", slug: "support", name: "Support" },
    ],
  }),
}));

vi.mock("@/hooks/useIntegrations", () => ({
  useAvailableIntegrations: () => ({ data: [{ name: "slack", hostedAppInstall: true }] }),
  useConnectedIntegrations: () => ({ data: [] }),
  useCreateIntegration: (organizationId: string) => ({
    mutateAsync: (payload: unknown) => requests.create(organizationId, payload),
  }),
}));

it("starts Slack authorization in the organization selected from the Marketplace entry point", async () => {
  const authorizeURL = "/api/v1/slack/oauth/start?integrationId=new-slack";
  requests.create.mockResolvedValue({
    data: { integration: { status: { browserAction: { url: authorizeURL } } } },
  });
  const assign = vi.spyOn(window.location, "assign").mockImplementation(() => {});
  try {
    render(
      <MemoryRouter initialEntries={["/slack/install"]}>
        <SlackInstall />
      </MemoryRouter>,
    );
    const user = userEvent.setup();
    await user.click(screen.getByRole("link", { name: "Support" }));
    await user.click(screen.getByRole("button", { name: "Connect Slack" }));
    expect(requests.create).toHaveBeenCalledWith("support", {
      integrationName: "slack",
      name: "Slack",
      configuration: { setupReturnPath: "/slack/install?organization=support" },
    });
    expect(assign).toHaveBeenCalledWith(authorizeURL);
  } finally {
    assign.mockRestore();
  }
});
