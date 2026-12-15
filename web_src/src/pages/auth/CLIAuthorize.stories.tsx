import type { Meta, StoryObj } from "@storybook/react-vite";
import { http, HttpResponse, delay } from "msw";
import { MemoryRouter, Route, Routes } from "react-router";
import { CLIAuthorize } from "./CLIAuthorize";

const url = "/account/cli/authorize/:requestId";

function approval(state = "pending") {
  const view = {
    account_id: "account-1",
    email: "dev@example.com",
    requested_at: "2026-12-15T10:30:00Z",
    state,
  };
  return [
    http.get(url, () => HttpResponse.json(view)),
    http.post(url, async ({ request }) => {
      const { decision } = (await request.json()) as { decision: "approve" | "deny" };
      return HttpResponse.json({ ...view, state: decision === "approve" ? "approved" : "denied" });
    }),
  ];
}

const meta = {
  title: "Auth/CLIAuthorize",
  component: CLIAuthorize,
  parameters: { layout: "fullscreen" },
  decorators: [
    (Story) => (
      <MemoryRouter initialEntries={["/cli/authorize/request-1"]}>
        <Routes>
          <Route path="/cli/authorize/:requestId" element={<Story />} />
        </Routes>
      </MemoryRouter>
    ),
  ],
} satisfies Meta<typeof CLIAuthorize>;
export default meta;
type Story = StoryObj<typeof meta>;

export const Loading: Story = {
  parameters: {
    msw: {
      handlers: [
        http.get(url, async () => {
          await delay("infinite");
        }),
      ],
    },
  },
};

export const Pending: Story = { parameters: { msw: { handlers: approval() } } };

export const Approved: Story = { parameters: { msw: { handlers: approval("approved") } } };

export const Closed: Story = { parameters: { msw: { handlers: approval("denied") } } };

export const Expired: Story = {
  parameters: {
    msw: { handlers: [http.get(url, () => HttpResponse.json({ error: "expired_token" }, { status: 404 }))] },
  },
};

export const LoadFailed: Story = {
  parameters: {
    msw: { handlers: [http.get(url, () => HttpResponse.json({ error: "server_error" }, { status: 500 }))] },
  },
};
