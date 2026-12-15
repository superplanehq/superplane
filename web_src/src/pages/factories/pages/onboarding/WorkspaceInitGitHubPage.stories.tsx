import type { MeDescribeVcsProviderOnboardingResponse } from "@/api-client";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { delay, http, HttpResponse } from "msw";
import { useState, type ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { userEvent, within } from "storybook/test";
import { WorkspaceInitGitHubPage } from "./WorkspaceInitGitHubPage";

const githubEndpoint = "/api/v1/me/vcs/github";
const onboardingEndpoint = `${githubEndpoint}/onboarding`;
const sessionEndpoint = "/api/v1/workspace-init/session";
const setupPath = "/github/workspace-init";
const cliAuthorizationPath = `${setupPath}?${new URLSearchParams({
  callback: "http://127.0.0.1:49152/callback",
  state: "storybook-workspace-init",
})}`;

const disconnected = { providerConfigured: true, accountConnectionRequired: true };
const connected = { ...disconnected, identity: { userId: "901", login: "alex" } };
const withRepository = {
  ...connected,
  repositories: [{ repositoryId: "141", installationId: "101", fullName: "acme/storefront", accountLogin: "acme" }],
};

function githubOnboarding(response: MeDescribeVcsProviderOnboardingResponse) {
  return http.get(onboardingEndpoint, () => HttpResponse.json(response));
}

function StoryQueries({ children }: { children: ReactNode }) {
  const [client] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}

const meta = {
  title: "Factories/Pages/Setup/Workspace init GitHub access",
  component: WorkspaceInitGitHubPage,
  decorators: [
    (Story, { id, parameters }) => (
      <StoryQueries key={id}>
        <MemoryRouter initialEntries={[parameters.setupPath ?? setupPath]}>
          <Story />
        </MemoryRouter>
      </StoryQueries>
    ),
  ],
  parameters: {
    layout: "fullscreen",
    msw: {
      handlers: {
        onboarding: githubOnboarding(disconnected),
        installations: [
          http.post(`${githubEndpoint}/installations:start`, () =>
            HttpResponse.json({ url: "about:blank#github-installation" }),
          ),
          http.post(`${githubEndpoint}/installations/101:configure`, () =>
            HttpResponse.json({ url: "about:blank#github-installation-settings" }),
          ),
        ],
        authorization: http.post(sessionEndpoint, () => HttpResponse.json({ redirect: "#cli-authorized" })),
      },
    },
  },
} satisfies Meta<typeof WorkspaceInitGitHubPage>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Loading: Story = {
  parameters: {
    msw: {
      handlers: {
        onboarding: http.get(onboardingEndpoint, async () => {
          await delay("infinite");
          return HttpResponse.json(disconnected);
        }),
      },
    },
  },
};

export const LoadFailure: Story = {
  parameters: {
    msw: {
      handlers: {
        onboarding: [
          http.get(onboardingEndpoint, () => HttpResponse.json({}, { status: 503 }), { once: true }),
          githubOnboarding(disconnected),
        ],
      },
    },
  },
};

export const ConnectGitHub: Story = {};

export const CreateGitHubApp: Story = {
  parameters: {
    setupPath: `${setupPath}?organizationId=048a1cf9-3d89-4f86-a58c-e5ad03e84cd1`,
    msw: {
      handlers: {
        onboarding: githubOnboarding({ providerConfigured: false }),
        manifest: http.get("/api/v1/github/app/manifest", () => HttpResponse.json({ url: "#create-github-app" })),
      },
    },
  },
};

export const GrantRepositoryAccess: Story = {
  parameters: { msw: { handlers: { onboarding: githubOnboarding(connected) } } },
};

export const ChangeRepositoryAccess: Story = {
  parameters: { msw: { handlers: { onboarding: githubOnboarding(withRepository) } } },
};

export const PendingApproval: Story = {
  parameters: {
    msw: {
      handlers: {
        onboarding: githubOnboarding({ ...connected, pendingRequests: [{ requestId: "123", accountLogin: "acme" }] }),
      },
    },
  },
};

export const Synchronizing: Story = {
  parameters: { msw: { handlers: { onboarding: githubOnboarding({ ...connected, synchronizing: true }) } } },
};

export const AuthorizeCLI: Story = {
  parameters: { setupPath: cliAuthorizationPath, msw: { handlers: { onboarding: githubOnboarding(withRepository) } } },
};

export const AuthorizationFailure: Story = {
  parameters: {
    setupPath: cliAuthorizationPath,
    msw: {
      handlers: {
        onboarding: githubOnboarding(withRepository),
        authorization: http.post(sessionEndpoint, () =>
          HttpResponse.text("This setup session expired. Restart workspace setup in the CLI.", { status: 400 }),
        ),
      },
    },
  },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await userEvent.click(canvas.getByRole("button", { name: "Authorize CLI" }));
    await canvas.findByRole("alert");
  },
};
