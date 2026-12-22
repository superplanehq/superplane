import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it, vi } from "bun:test";
import { MemoryRouter, Route, Routes } from "react-router";
import { client } from "@/api-client/client.gen";
import type { OrganizationsOrganization } from "@/api-client";
import { General } from "./General";

vi.mock("@/hooks/usePageTitle", () => ({ usePageTitle: vi.fn() }));
vi.mock("@/hooks/useReportPageReady", () => ({ useReportPageReady: vi.fn() }));
vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ canAct: () => true, isLoading: false }),
}));

const SUBSCRIPTION_LIVE_MESSAGE =
  "Cancel the subscription in Billing before you delete the organization. You can delete it after the paid period ends.";
const organization: OrganizationsOrganization = { metadata: { id: "org-1", name: "Acme", slug: "acme" } };
const originalConfig = client.getConfig();
const originalAssign = window.location.assign;
let deleteResponse: Response;
let updateResponse: Response;
let portalResponse: Response;
let queryClient: QueryClient;

beforeEach(() => {
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  portalResponse = Response.json({ portalUrl: "https://polar.example/portal/session" });
  client.setConfig({
    baseUrl: "http://localhost",
    fetch: async (input) => {
      const url = input instanceof Request ? input.url : String(input);
      if (url.includes("billing-portal-session")) {
        return portalResponse.clone();
      }
      if (input instanceof Request && input.method === "PATCH") {
        return updateResponse.clone();
      }
      return deleteResponse.clone();
    },
  });
});

afterEach(() => {
  queryClient.clear();
  client.setConfig(originalConfig);
  window.location.assign = originalAssign;
});

function renderGeneralSettings() {
  render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={["/org-1/settings/general"]}>
        <Routes>
          <Route path="/:organizationId/settings/general" element={<General organization={organization} />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function deleteOrganization() {
  renderGeneralSettings();
  fireEvent.click(screen.getByRole("button", { name: "Delete Organization..." }));
  fireEvent.change(screen.getByLabelText('Type "Acme" to confirm'), { target: { value: "Acme" } });
  fireEvent.click(screen.getByRole("button", { name: "Delete Organization" }));
}

it.each(["", "   "])("rejects a blank organization name (%j) and saves the corrected name", async (blankName) => {
  const update = vi.fn(async (_request: RequestInfo | URL) => Response.json({}));
  client.setConfig({ fetch: update });
  renderGeneralSettings();
  const name = screen.getByRole("textbox", { name: "Organization Name" });
  const successMessage = "Organization updated successfully";
  const save = () => fireEvent.click(screen.getByRole("button", { name: "Save Changes" }));

  save();
  expect(await screen.findByText(successMessage)).toBeInTheDocument();
  update.mockClear();

  fireEvent.change(name, { target: { value: blankName } });
  await act(async () => {
    save();
  });
  expect(name).toHaveAccessibleDescription("Name is required.");
  expect(update).not.toHaveBeenCalled();
  expect(screen.queryByText(successMessage)).not.toBeInTheDocument();

  fireEvent.change(name, { target: { value: "  North Star  " } });
  expect(screen.queryByText("Name is required.")).not.toBeInTheDocument();
  save();

  expect(await screen.findByText(successMessage)).toBeInTheDocument();
  expect(update).toHaveBeenCalledTimes(1);
  const [request] = update.mock.calls[0];
  expect(await new Request(request).json()).toEqual({ organization: { metadata: { name: "North Star" } } });
  expect(name).toHaveValue("North Star");
});

it("accepts an organization name with 255 code points and blocks a longer name", async () => {
  const user = userEvent.setup();
  const name = `${"a".repeat(254)}🚀`;
  updateResponse = Response.json({ organization: { metadata: { ...organization.metadata, name } } });

  renderGeneralSettings();
  const input = screen.getByRole("textbox", { name: "Organization Name" });
  const save = screen.getByRole("button", { name: "Save Changes" });

  await user.clear(input);
  await user.paste(` ${name} `);
  expect(input).toHaveValue(` ${name} `);
  expect(save).toBeEnabled();

  fireEvent.change(input, { target: { value: `${name}b` } });
  expect(save).toBeDisabled();
  expect(input).toBeInvalid();

  fireEvent.change(input, { target: { value: ` ${name} ` } });
  await user.click(save);
  expect(await screen.findByText("Organization updated successfully")).toBeInTheDocument();
  expect(input).toHaveValue(name);
});

it("shows the API validation message when saving organization settings fails", async () => {
  const message = "Organization slug is already in use.";
  updateResponse = Response.json({ code: 3, message }, { status: 400 });

  renderGeneralSettings();
  fireEvent.change(screen.getByRole("textbox", { name: "Organization slug" }), {
    target: { value: "another-org" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Save Changes" }));

  expect(await screen.findByText(message)).toBeInTheDocument();
});

it("explains a live subscription and opens the billing portal", async () => {
  deleteResponse = Response.json(
    {
      code: 9,
      message: SUBSCRIPTION_LIVE_MESSAGE,
      details: [
        {
          "@type": "type.googleapis.com/google.rpc.ErrorInfo",
          domain: "superplane.com",
          reason: "ORGANIZATION_SUBSCRIPTION_LIVE",
        },
      ],
    },
    { status: 400 },
  );
  const assign = vi.fn();
  window.location.assign = assign;

  deleteOrganization();

  expect(await screen.findByText(SUBSCRIPTION_LIVE_MESSAGE, { exact: false })).toBeInTheDocument();

  // The portal session is organization-scoped, so canceling the subscription
  // must not depend on a workspace.
  fireEvent.click(screen.getByRole("button", { name: "Open Billing" }));
  await waitFor(() => expect(assign).toHaveBeenCalledWith("https://polar.example/portal/session"));
});

it("shows an error when the billing portal cannot be opened", async () => {
  deleteResponse = Response.json(
    {
      code: 9,
      message: SUBSCRIPTION_LIVE_MESSAGE,
      details: [
        {
          "@type": "type.googleapis.com/google.rpc.ErrorInfo",
          domain: "superplane.com",
          reason: "ORGANIZATION_SUBSCRIPTION_LIVE",
        },
      ],
    },
    { status: 400 },
  );
  portalResponse = new Response("", { status: 500 });
  const assign = vi.fn();
  window.location.assign = assign;

  deleteOrganization();

  fireEvent.click(await screen.findByRole("button", { name: "Open Billing" }));
  expect(await screen.findByText("Could not open the billing portal. Please try again.")).toBeInTheDocument();
  expect(assign).not.toHaveBeenCalled();
});

it("shows the fallback text when the failure has no message", async () => {
  deleteResponse = new Response("", { status: 500 });

  deleteOrganization();

  expect(await screen.findByText("Failed to delete organization. Please try again.")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Open Billing" })).not.toBeInTheDocument();
});
