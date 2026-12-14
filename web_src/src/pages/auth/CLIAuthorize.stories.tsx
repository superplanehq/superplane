import type { Meta, StoryObj } from "@storybook/react-vite";
import { http, HttpResponse, delay } from "msw";
import { MemoryRouter, Route, Routes } from "react-router";
import { CLIAuthorize } from "./CLIAuthorize";

const url = "/account/cli/authorize/:requestId";

function approval(organizations: { id: string; name: string }[] | null, state = "pending") {
  return http.get(url, () =>
    HttpResponse.json({ email: "dev@example.com", user_code: "ABCD-EFGH", state, organizations }),
  );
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

export const NoOrganizations: Story = { parameters: { msw: { handlers: [approval([])] } } };

export const OneOrganization: Story = {
  parameters: { msw: { handlers: [approval([{ id: "org-1", name: "Acme" }])] } },
};

export const SeveralOrganizations: Story = {
  parameters: {
    msw: {
      handlers: [
        approval([
          { id: "org-1", name: "Acme" },
          { id: "org-2", name: "Globex" },
        ]),
      ],
    },
  },
};

export const Approved: Story = { parameters: { msw: { handlers: [approval([], "approved")] } } };

export const Closed: Story = { parameters: { msw: { handlers: [approval([], "denied")] } } };

export const Expired: Story = {
  parameters: {
    msw: { handlers: [http.get(url, () => HttpResponse.json({ error: "expired_token" }, { status: 410 }))] },
  },
};

export const LoadFailed: Story = {
  parameters: {
    msw: { handlers: [http.get(url, () => HttpResponse.json({ error: "server_error" }, { status: 500 }))] },
  },
};
