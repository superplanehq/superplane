import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { delay, http, HttpResponse } from "msw";
import { useState, type ReactNode } from "react";
import { MemoryRouter, Route, Routes } from "react-router";
import type {
  MeDescribeVcsProviderOnboardingResponse,
  OrganizationsDescribeOrganizationBillingResponse,
} from "@/api-client";
import { CLIWorkspaceOnboarding } from "./CLIWorkspaceOnboarding";
import { CONNECT_AGENT } from "../../__fixtures__/setupStoryFixtures";

const requestUrl = "/account/cli/workspace-onboarding/:requestId";
const pending = { organization_id: "acme", repository_access_required: false, billing_required: false };
const billingPending = { ...pending, repository: "acme/api", billing_required: true };
const ready = { ...pending, repository: "acme/api", status: "ready" };
const savedCardBilling: OrganizationsDescribeOrganizationBillingResponse = {
  billingEnabled: true,
  hasPaymentMethod: true,
  availablePlans: [{ key: "pay_as_you_go", name: "Pay-as-you-go", seatMaximum: 10 }],
};

function setupHandler(describeSetup: () => typeof pending & { status?: string; repository?: string }) {
  return http.post(requestUrl, async ({ request }) => {
    const { cancel, repository } = (await request.json()) as { cancel?: boolean; repository?: string };
    const setup = describeSetup();
    if (cancel) return HttpResponse.json({ ...setup, status: "cancelled" });
    if (repository) return HttpResponse.json({ ...ready, repository });
    return HttpResponse.json({ status: "pending", ...setup });
  });
}

function githubHandler(response: MeDescribeVcsProviderOnboardingResponse) {
  return http.get("/api/v1/me/vcs/github/onboarding", () => HttpResponse.json(response));
}

function billingHandlers(describeBilling: () => OrganizationsDescribeOrganizationBillingResponse, isAdmin = true) {
  return [
    http.get("/api/v1/me", () =>
      HttpResponse.json({ user: { permissions: isAdmin ? [{ resource: "org", action: "update" }] : [] } }),
    ),
    http.get("/api/v1/organizations/acme/billing", () => HttpResponse.json(describeBilling())),
  ];
}

function StoryRouter({ children }: { children: ReactNode }) {
  const [client] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  return (
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={["/cli/workspace-onboarding/request-1"]}>
        <Routes>
          <Route path="/cli/workspace-onboarding/:requestId" element={children} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

const meta = {
  title: "Factories/Onboarding/CLI Workspace Setup",
  component: CLIWorkspaceOnboarding,
  parameters: { layout: "fullscreen" },
  decorators: [
    (Story, { id }) => (
      <StoryRouter key={id}>
        <Story />
      </StoryRouter>
    ),
  ],
} satisfies Meta<typeof CLIWorkspaceOnboarding>;
export default meta;
type Story = StoryObj<typeof meta>;

export const Loading: Story = {
  parameters: { msw: { handlers: [http.post(requestUrl, () => delay("infinite"))] } },
};

function githubStory(data: MeDescribeVcsProviderOnboardingResponse, repository?: string): Story {
  return {
    parameters: {
      msw: {
        handlers: [
          setupHandler(() => ({
            ...pending,
            repository,
            repository_access_required: true,
            repository_host: "github.com",
          })),
          http.get("/api/v1/organizations/acme", () =>
            HttpResponse.json({ organization: { metadata: { name: "Acme" } } }),
          ),
          githubHandler(data),
          http.post("/api/v1/me/vcs/github/installations:verify", () => HttpResponse.json({})),
        ],
      },
    },
  };
}
const account = { providerConfigured: true, accountConnectionRequired: true };
const connected = {
  ...account,
  identity: { userId: "1", login: "octocat" },
  identities: [
    { userId: "1", login: "octocat" },
    { userId: "2", login: "engineering" },
  ],
};
export const ConnectGitHub = githubStory(account);
export const CreateApp = githubStory({ providerConfigured: false });
export const GrantAccess = githubStory(connected, "acme/payments");
export const LongRepository = githubStory(
  connected,
  "acme/payments-processing-infrastructure-integration-tests-and-benchmarks",
);
export const Waiting = githubStory({ ...connected, pendingRequests: [{ accountLogin: "acme" }] }, "acme/payments");
export const GrantRepositories = githubStory(connected);
export const ContinueInTerminal: Story = {
  parameters: { msw: { handlers: [setupHandler(() => ({ ...pending, status: "ready" }))] } },
};
export const Failed: Story = {
  parameters: {
    msw: {
      handlers: [http.post(requestUrl, () => HttpResponse.json({ error: "setup_unavailable" }, { status: 409 }))],
    },
  },
};

let planSelected = false;
export const BillingSetup: Story = {
  beforeEach: () => {
    planSelected = false;
  },
  parameters: {
    msw: {
      handlers: [
        ...billingHandlers(() => ({ ...savedCardBilling, planCategory: planSelected ? "paid" : "none" })),
        http.post("/api/v1/organizations/acme/billing/select-plan", () => {
          planSelected = true;
          return HttpResponse.json({});
        }),
        setupHandler(() => (planSelected ? ready : billingPending)),
      ],
    },
  },
};

export const SubscriptionRecovery: Story = {
  parameters: {
    msw: {
      handlers: [
        ...billingHandlers(() => ({ ...savedCardBilling, polarSubscriptionStatus: "past_due" })),
        setupHandler(() => billingPending),
      ],
    },
  },
};

export const BillingNeedsAdmin: Story = {
  parameters: {
    msw: { handlers: [...billingHandlers(() => savedCardBilling, false), setupHandler(() => billingPending)] },
  },
};

export const BillingUnavailable: Story = {
  parameters: {
    msw: {
      handlers: [...billingHandlers(() => ({ billingEnabled: false })), setupHandler(() => billingPending)],
    },
  },
};

export const Ready: Story = { parameters: { msw: { handlers: [setupHandler(() => ready)] } } };

export const ConnectAgent: Story = {
  parameters: {
    msw: {
      handlers: [
        setupHandler(() => ({
          ...pending,
          repository: "acme/api",
          model_sources: { browser_setup_required: true, connectable: CONNECT_AGENT.connectable },
        })),
        ...billingHandlers(() => savedCardBilling),
        http.get("/api/v1/organizations/acme", () =>
          HttpResponse.json({ organization: { metadata: { slug: "acme" } } }),
        ),
        http.get("/api/v1/organizations/acme/workspace-usage", () => HttpResponse.json({})),
        http.get("/api/v1/organizations/acme/integrations", () => HttpResponse.json({ integrations: [] })),
        http.get("/api/v1/integrations", () => HttpResponse.json({ integrations: [] })),
        http.get("/api/v1/me/codex-connection", () =>
          HttpResponse.json({ connection: { eligible: true, status: "disconnected" } }),
        ),
      ],
    },
  },
};

export const Cancelled: Story = {
  parameters: { msw: { handlers: [setupHandler(() => ({ ...pending, status: "cancelled" }))] } },
};

export const Expired: Story = {
  parameters: {
    msw: { handlers: [http.post(requestUrl, () => HttpResponse.json({ error: "expired" }, { status: 410 }))] },
  },
};
