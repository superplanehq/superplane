import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { type ReactNode, useState } from "react";
import { MemoryRouter } from "react-router";
import { SlackInstall } from "./SlackInstall";

const installPath = "/slack/install";
const organizations = [
  { id: "engineering-id", slug: "engineering", name: "Engineering" },
  { id: "support-id", slug: "support", name: "Support" },
];
const supportPath = `${installPath}?organization=support`;
const connection = {
  metadata: { id: "support-slack", name: "Slack", integrationName: "slack" },
  status: { state: "ready" },
};

function installHandlers(hostedAppInstall = true, connected = false) {
  return [
    http.get("/organizations", () => HttpResponse.json(organizations)),
    http.get("/api/v1/integrations", () => HttpResponse.json({ integrations: [{ name: "slack", hostedAppInstall }] })),
    http.get("/api/v1/organizations/:id/integrations", () =>
      HttpResponse.json({ integrations: connected ? [connection] : [] }),
    ),
  ];
}

function InstallPreview({ children, path }: { children: ReactNode; path: string }) {
  const [queryClient] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  return (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[path]}>{children}</MemoryRouter>
    </QueryClientProvider>
  );
}

const meta = {
  title: "Auth/Slack install",
  component: SlackInstall,
  parameters: { layout: "fullscreen", msw: { handlers: installHandlers() } },
  decorators: [
    (Story, { parameters }) => (
      <InstallPreview path={parameters.path ?? installPath}>
        <Story />
      </InstallPreview>
    ),
  ],
} satisfies Meta<typeof SlackInstall>;
export default meta;
type Story = StoryObj<typeof meta>;

export const ChooseOrganization: Story = {};

export const AuthorizationUnavailable: Story = {
  parameters: { path: supportPath, msw: { handlers: installHandlers(false) } },
};

export const AuthorizationCanceled: Story = {
  parameters: { path: `${supportPath}&slackError=denied` },
};

export const Connected: Story = {
  parameters: {
    path: `${supportPath}&slackIntegrationId=${connection.metadata.id}`,
    msw: { handlers: installHandlers(true, true) },
  },
};
