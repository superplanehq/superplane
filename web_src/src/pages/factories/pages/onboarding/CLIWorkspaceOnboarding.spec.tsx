import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "bun:test";
import { MemoryRouter, Route, Routes } from "react-router";
import type { ReactNode } from "react";
import { Button } from "@/components/ui/button";
import {
  consumeIntegrationSetupReturn,
  peekIntegrationSetupReturn,
  rememberIntegrationSetupReturn,
} from "@/lib/integrationSetupReturn";
import type { IntegrationSelections } from "@/pages/home/homeIntegrationStatus";
import { CLIWorkspaceOnboarding } from "./CLIWorkspaceOnboarding";

const github = vi.hoisted(() => ({
  identity: undefined as { login: string; userId: string } | undefined,
  pending: [] as string[],
  repositories: ["acme/api"],
  switchAccount: vi.fn(),
}));
const bitbucket = vi.hoisted(() => ({
  identities: [
    { login: "member", providerUserId: "1b02d82d-0414-45f2-bb06-6d586ce87b01" },
    { login: "work", providerUserId: "a193dbe4-e722-42b6-888f-182a30b8bf20" },
  ],
  switchAccount: vi.fn(),
  repositories: ["team/api"],
  checkAccess: vi.fn(),
}));
const billing = vi.hoisted(() => ({
  subscriptionStatus: undefined as string | undefined,
  configured: true,
  canManage: true,
  hasCard: true,
  planCategory: "paid",
}));
vi.mock("@/hooks/useIntegrations", () => ({
  useConnectedIntegrations: () => ({
    data: ["other.ghe.com", "acme.ghe.com"].map((host) => ({
      metadata: { id: host, name: host, integrationName: "github" },
      status: {
        state: "ready",
        properties: [
          { name: "host", value: host },
          { name: "appInstallationURL", value: `https://${host}/organizations/acme/settings/installations/101` },
        ],
      },
    })),
  }),
  useCreateIntegration: () => ({
    mutateAsync: async () => ({ data: { integration: { metadata: { id: "new-app" } } } }),
  }),
}));
vi.mock("@/hooks/useOrganizationWorkspaceUsage", () => ({ useOrganizationWorkspaceUsage: () => ({}) }));
vi.mock("./CustomProviderConnectDialog", () => ({ OnboardingConnectDialogs: () => null }));
vi.mock("@/pages/home/useIntegrationConnectDialog", () => ({
  useIntegrationConnectDialog: ({
    organizationId,
    returnTo,
    onSelectionsChange,
  }: {
    organizationId: string;
    returnTo: string;
    onSelectionsChange: (next: IntegrationSelections) => void;
  }) => ({
    requestConnect: (id: string) => {
      if (id === "openrouter") return rememberIntegrationSetupReturn(organizationId, returnTo, "openrouter-1");
      onSelectionsChange({ [id]: { id: "key", name: "org-key", ready: true } });
    },
  }),
}));
vi.mock("../../subscriptions/SubscriptionConnectionSetupDialog", () => ({
  SubscriptionConnectionSetupDialog: ({ provider, onConnected }: { provider: string; onConnected: () => void }) => (
    <Button onClick={onConnected}>Complete {provider} connection</Button>
  ),
}));
vi.mock("./useGitHubOnboarding", () => ({
  useGitHubInstallationChecks: () => undefined,
  useGitHubOnboarding: () => ({
    data: {
      providerConfigured: true,
      accountConnectionRequired: true,
      identity: github.identity,
      identities: [
        { login: "member", userId: "1" },
        { login: "work", userId: "2" },
      ],
      pendingRequests: github.pending.map((accountLogin) => ({ accountLogin })),
      repositories: github.repositories.map((fullName) => ({ fullName })),
    },
    selectIdentity: {
      mutate: github.switchAccount,
    },
  }),
}));
vi.mock("@/hooks/useOrganizationData", () => ({
  useOrganization: () => ({ data: { metadata: { name: "Engineering", slug: "engineering" } } }),
}));
vi.mock("@/contexts/PermissionsProvider", () => ({
  PermissionsProvider: ({ children }: { children: ReactNode }) => children,
}));
vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ canAct: () => billing.canManage, isLoading: false }),
}));
vi.mock("@/hooks/useOrganizationBilling", () => ({
  useOrganizationBilling: () => ({
    isSuccess: true,
    data: {
      billingEnabled: billing.configured,
      hasPaymentMethod: billing.hasCard,
      requirePaymentMethod: true,
      planCategory: billing.subscriptionStatus ? "free" : billing.planCategory,
      polarSubscriptionStatus: billing.subscriptionStatus,
      availablePlans: [{ key: "pay_as_you_go" }],
    },
    refetch: async () => undefined,
  }),
}));
vi.mock("@/contexts/useAccount", () => ({
  useAccount: () => ({ account: { email: "member@example.com" }, refreshAccount: async () => undefined }),
}));
vi.mock("./onboardingCardPlan", () => ({
  createOnboardingCardSession: async () => ({ token: "test-session", origin: "https://sandbox.polar.sh" }),
  resumeOnboardingPlan: async () => false,
}));

const originalFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = originalFetch;
  github.identity = undefined;
  github.pending = [];
  github.repositories = ["acme/api"];
  github.switchAccount.mockClear();
  bitbucket.switchAccount.mockClear();
  bitbucket.repositories = ["team/api"];
  bitbucket.checkAccess.mockClear();
  billing.subscriptionStatus = undefined;
  billing.configured = true;
  billing.canManage = true;
  billing.hasCard = true;
  billing.planCategory = "paid";
  consumeIntegrationSetupReturn("engineering");
  window.localStorage.clear();
  window.sessionStorage.clear();
  window.history.replaceState(null, "", "/");
});

const path = "/cli/workspace-onboarding/b3008823-f37a-4104-9767-c725473f9bb6";

function start(state: Record<string, unknown>, search = "", firstError?: string) {
  const calls: unknown[] = [];
  window.history.replaceState(null, "", path + search);
  globalThis.fetch = vi.fn(async (input: RequestInfo | URL, init: RequestInit) => {
    if (input instanceof Request) {
      const requestPath = new URL(input.url).pathname;
      if (requestPath === "/api/v1/me/vcs/bitbucket/onboarding") {
        bitbucket.checkAccess();
        return Response.json({
          providerConfigured: true,
          identity: bitbucket.identities[0],
          identities: bitbucket.identities,
          repositories: bitbucket.repositories.map((fullName) => ({ fullName })),
        });
      }
      if (requestPath === "/api/v1/me/vcs/bitbucket/installations:start") {
        return Response.json({ url: "https://bitbucket.org/example/install" });
      }
      if (requestPath === "/api/v1/me/vcs/bitbucket/identity") {
        const { providerUserId } = await input.json();
        bitbucket.switchAccount(providerUserId);
        return Response.json({});
      }
    }
    expect(input).toBe("/account" + path);
    const body = JSON.parse(String(init.body));
    calls.push(body);
    if (calls.length === 1 && firstError) return Response.json({ error: firstError }, { status: 400 });
    if (body.repository_host) {
      return Response.json({
        ...state,
        organization_id: "org",
        status: "pending",
        repository_host: body.repository_host,
      });
    }
    return Response.json({
      organization_id: "org",
      repository_host: "github.com",
      status: calls.length === 1 ? "pending" : body.cancel ? "cancelled" : "ready",
      ...(calls.length === 1 ? state : { repository: body.repository ?? state.repository }),
    });
  }) as unknown as typeof fetch;
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const page = () => (
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[path + search]}>
        <Routes>
          <Route path="/cli/workspace-onboarding/:requestId" element={<CLIWorkspaceOnboarding />} />
          <Route path="/engineering/organization/integrations/github/setup" element={<div>Enterprise setup</div>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>
  );
  const { rerender } = render(page());
  return { calls, refresh: () => rerender(page()) };
}

it("uses the selected Git provider before returning to the terminal", async () => {
  const { calls } = start({ repository_access_required: true, repository_host: undefined }, "?grant=1");
  await userEvent.click(await screen.findByRole("button", { name: /Bitbucket/ }));
  expect(await screen.findByRole("button", { name: "Grant access on Bitbucket" })).toBeVisible();
  await userEvent.click(screen.getByRole("button", { name: "Continue in terminal" }));
  await screen.findByTestId("cli-setup-ready");
  expect(calls).toEqual([{}, { repository_host: "bitbucket.org" }, { continue_in_terminal: true }]);
});

it("finds the requested Bitbucket repository after the installation popup closes", async () => {
  const popup = { closed: false, location: { replace: vi.fn() }, opener: window };
  const open = vi.spyOn(window, "open").mockReturnValue(popup as unknown as Window);
  try {
    const { calls } = start({
      repository: "team/service",
      repository_host: "bitbucket.org",
      repository_access_required: true,
    });
    await userEvent.click(await screen.findByRole("button", { name: "Grant access on Bitbucket" }));
    await waitFor(() => expect(popup.location.replace).toHaveBeenCalled());
    const checksBeforeClose = bitbucket.checkAccess.mock.calls.length;
    popup.closed = true;
    await waitFor(() => expect(bitbucket.checkAccess.mock.calls.length).toBeGreaterThan(checksBeforeClose), {
      timeout: 2_500,
    });
    bitbucket.repositories.push("team/service");
    await screen.findByTestId("cli-setup-ready", {}, { timeout: 5_000 });
    expect(calls).toEqual([{}, { repository: "team/service" }]);
  } finally {
    open.mockRestore();
  }
});

it("lets a member cancel before connecting GitHub", async () => {
  const { calls } = start({ repository_access_required: true });
  await screen.findByTestId("cli-connect-github");
  await userEvent.click(screen.getByRole("button", { name: "Cancel setup" }));
  await screen.findByTestId("cli-setup-cancelled");
  expect(calls[1]).toEqual({ cancel: true });
});

it("returns to the terminal without selecting a repository when another owner awaits approval", async () => {
  github.identity = { login: "member", userId: "1" };
  github.pending = ["other"];
  github.repositories = [];
  const { calls, refresh } = start({ repository_access_required: true });
  await screen.findByTestId("cli-github-waiting");
  github.repositories = ["acme/api", "acme/web"];
  refresh();
  expect(await screen.findByTestId("cli-setup-ready")).toHaveTextContent(/terminal/i);
  expect(calls[1]).toEqual({ continue_in_terminal: true });
});

it("keeps the grant action available when the terminal asks for more repositories", async () => {
  github.identity = { login: "member", userId: "1" };
  const { calls } = start({ repository_access_required: false }, "?grant=1");
  await screen.findByTestId("cli-grant-access");
  expect(calls).toEqual([{}]);
  await userEvent.click(screen.getByRole("button", { name: "Continue in terminal" }));
  expect(calls[1]).toEqual({ continue_in_terminal: true });
});

it("requests a GitHub installation that returns to grant mode", async () => {
  github.identity = { login: "member", userId: "1" };
  const { calls } = start({ repository_access_required: false }, "?grant=1");
  await userEvent.click(await screen.findByRole("button", { name: "Grant access on GitHub" }));
  expect(calls).toEqual([{}, { install: true, grant_access: true }]);
});

it("keeps the grant request when connecting a GitHub account", async () => {
  const assign = vi.spyOn(window.location, "assign").mockImplementation(() => {});
  try {
    start({ repository_access_required: true }, "?grant=1");
    await userEvent.click(await screen.findByTestId("cli-connect-github"));
    const url = new URL(String(assign.mock.calls[0][0]), window.location.origin);
    expect(url.searchParams.get("redirect")).toBe(window.location.pathname + "?grant=1");
  } finally {
    assign.mockRestore();
  }
});

it("returns Enterprise setup to the same grant request using the organization slug", async () => {
  start({ repository_access_required: true, repository_host: "new.ghe.com" }, "?grant=1");
  await userEvent.click(await screen.findByRole("button", { name: "Set up GitHub Enterprise" }));
  await screen.findByText("Enterprise setup");
  expect(peekIntegrationSetupReturn("engineering")).toBe(window.location.pathname + "?grant=1");
});

it("lets the user grant more access on the selected Enterprise host before returning to the terminal", async () => {
  rememberIntegrationSetupReturn("engineering", path + "?grant=1");
  const { calls } = start({ repository_access_required: false, repository_host: "acme.ghe.com" }, "?grant=1");
  const link = await screen.findByRole("link");
  expect(peekIntegrationSetupReturn("engineering")).toBeNull();
  expect(link).toHaveAttribute("href", "https://acme.ghe.com/organizations/acme/settings/installations/101");
  await userEvent.click(screen.getByRole("button", { name: "Continue in terminal" }));
  expect(calls).toEqual([{}, { continue_in_terminal: true }]);
});

it("checks access again after the user adds a requested repository to an existing Enterprise app", async () => {
  const { calls } = start({
    repository: "acme/api",
    repository_host: "acme.ghe.com",
    repository_access_required: true,
  });
  expect(await screen.findByRole("link")).toHaveAttribute(
    "href",
    "https://acme.ghe.com/organizations/acme/settings/installations/101",
  );
  expect(screen.queryByTestId("first-run-back")).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: "Check access" }));
  await screen.findByTestId("cli-setup-ready");
  expect(calls).toEqual([{}, { continue_in_terminal: true }]);
});

it("can change providers before selecting a repository in the terminal", async () => {
  const { calls } = start({ repository_host: "acme.ghe.com", repository_access_required: false }, "?grant=1");
  await userEvent.click(await screen.findByTestId("first-run-back"));
  await userEvent.click(await screen.findByRole("button", { name: /Bitbucket/ }));
  await screen.findByRole("button", { name: "Grant access on Bitbucket" });
  expect(calls).toEqual([{}, { repository_host: "bitbucket.org" }]);
});

it("rechecks billing after checkout without asking for a repository", async () => {
  const { calls } = start({ repository: "acme/api", billing_required: true }, "?card_setup=1&plan=pay_as_you_go");
  await screen.findByTestId("cli-setup-ready");
  expect(calls).toHaveLength(2);
  expect(screen.queryByTestId("cli-connect-github")).toBeNull();
});

it("shows starting credits before opening the card form for a new Pay-as-you-go organization", async () => {
  billing.hasCard = false;
  billing.planCategory = "none";
  start({ repository: "acme/api", billing_required: true });

  expect(await screen.findByRole("complementary", { name: "Credit balance preview" })).toBeVisible();
  expect(screen.queryByTitle("Secure card setup")).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: "Continue to card setup" }));
  expect(await screen.findByTitle("Secure card setup")).toBeInTheDocument();
  expect(screen.getByRole("complementary", { name: "Credit balance preview" })).toBeVisible();
});

it.each([
  { obstacle: "a member needs an admin", configured: true, canManage: false, heading: "Billing setup required" },
  { obstacle: "billing is unconfigured", configured: false, canManage: true, heading: "Billing setup is unavailable" },
])("lets setup continue after billing is resolved when $obstacle", async ({ configured, canManage, heading }) => {
  billing.configured = configured;
  billing.canManage = canManage;
  billing.hasCard = false;
  const { calls } = start({ repository: "acme/api", billing_required: true });

  await screen.findByRole("heading", { name: heading });
  expect(screen.queryByTitle("Secure card setup")).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: "Check billing" }));
  await screen.findByTestId("cli-setup-ready");
  expect(calls).toEqual([{}, { continue_in_terminal: true }]);
});

it.each(["subscription", "key"])("checks the %s connection before it returns to the terminal", async (kind) => {
  const { calls } = start({
    repository: "acme/api",
    model_sources: { browser_setup_required: true, connectable: [{ id: "claude-subscription" }, { id: "openai" }] },
  });

  await screen.findByTestId("first-run-agent");
  expect(screen.queryByRole("button", { name: "Connect Codex" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Connect Anthropic" })).toBeNull();
  if (kind === "subscription") {
    await userEvent.click(screen.getByRole("button", { name: "Connect Claude" }));
    expect(calls).toEqual([{}]);
    await userEvent.click(screen.getByRole("button", { name: "Complete claude connection" }));
  } else {
    await userEvent.click(screen.getByRole("button", { name: "Connect OpenAI" }));
  }
  await screen.findByTestId("cli-setup-ready");
  expect(calls).toEqual([{}, { continue_in_terminal: true }]);
});

it("tells the member when no model source is ready after Check connection", async () => {
  const pending = {
    organization_id: "org",
    repository_host: "github.com",
    status: "pending",
    repository: "acme/api",
    model_sources: { browser_setup_required: true, connectable: [{ id: "openai" }] },
  };
  const calls: unknown[] = [];
  window.history.replaceState(null, "", path);
  globalThis.fetch = vi.fn(async (_url: string, init: RequestInit) => {
    calls.push(JSON.parse(String(init.body)));
    return Response.json(pending);
  }) as unknown as typeof fetch;
  render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/cli/workspace-onboarding/:requestId" element={<CLIWorkspaceOnboarding />} />
      </Routes>
    </MemoryRouter>,
  );
  await screen.findByTestId("first-run-agent");
  expect(screen.queryByText(/No model source is ready yet/)).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: "Check connection" }));
  expect(await screen.findByText(/No model source is ready yet/)).toBeTruthy();
  await userEvent.click(screen.getByRole("button", { name: "Check connection" }));
  await waitFor(() => expect(calls).toEqual([{}, { continue_in_terminal: true }, { continue_in_terminal: true }]));
  expect(screen.queryByTestId("cli-setup-ready")).toBeNull();
});

it("opens integration settings and checks again after a provider is repaired", async () => {
  const { calls } = start({
    repository: "acme/api",
    model_sources: { browser_setup_required: true, unavailable: [{ id: "openai", display_name: "OpenAI" }] },
  });
  const link = await screen.findByRole("link", { name: "Open integration settings" });
  expect(link).toHaveAttribute("href", "/engineering/organization/integrations");
  expect(link).toHaveAttribute("target", "_blank");
  await userEvent.click(screen.getByRole("button", { name: "Check connection" }));
  await screen.findByTestId("cli-setup-ready");
  expect(calls).toEqual([{}, { continue_in_terminal: true }]);
});

it("continues to billing when a grant link already has a selected repository", async () => {
  const { calls } = start({ repository: "acme/api", billing_required: true }, "?grant=1");
  await waitFor(() => expect(calls).toHaveLength(1));
  expect(screen.queryByTestId("cli-connect-github")).toBeNull();
  expect(screen.queryByTestId("cli-bitbucket-status")).toBeNull();
});

it("returns OpenRouter authorization to the CLI link after the organization URL switches to its slug", async () => {
  start({
    repository: "acme/api",
    model_sources: { browser_setup_required: true, connectable: [{ id: "openrouter" }] },
  });
  await userEvent.click(await screen.findByRole("button", { name: "Connect OpenRouter" }));
  expect(peekIntegrationSetupReturn("engineering")).toBe(window.location.pathname);
});

it.each(["paused", "past_due"])("lets an admin fix a %s subscription and recheck billing", async (status) => {
  billing.subscriptionStatus = status;
  const { calls } = start({ repository: "acme/api", billing_required: true });

  const billingLink = await screen.findByRole("link", { name: /open billing settings/i });
  expect(billingLink).toHaveAttribute("href", "/org/organization/billing");
  expect(billingLink).toHaveAttribute("target", "_blank");
  await userEvent.click(screen.getByRole("button", { name: "Check billing" }));
  await screen.findByTestId("cli-setup-ready");
  expect(calls).toEqual([{}, { continue_in_terminal: true }]);
});

it.each([
  { provider: "github", host: "github.com", switchAccount: github.switchAccount, id: "2" },
  {
    provider: "bitbucket",
    host: "bitbucket.org",
    switchAccount: bitbucket.switchAccount,
    id: bitbucket.identities[1].providerUserId,
  },
])(
  "can switch $provider accounts before granting access to a requested repository",
  async ({ provider, host, switchAccount, id }) => {
    github.identity = { login: "member", userId: "1" };
    const { calls } = start({ repository: "team/service", repository_host: host, repository_access_required: true });
    await screen.findByTestId("cli-grant-access");
    expect(screen.getByText("Engineering")).toBeVisible();
    await userEvent.click(screen.getByTestId(`first-run-switch-${provider}-account`));
    await userEvent.click(screen.getByRole("menuitemradio", { name: "work" }));
    await waitFor(() => expect(switchAccount.mock.calls[0]?.[0]).toBe(id));
    expect(calls).toEqual([{}]);
  },
);

it("advances automatically when GitHub approves access for the requested owner", async () => {
  github.identity = { login: "member", userId: "1" };
  github.pending = ["team"];
  const { calls, refresh } = start({ repository: "team/service", repository_access_required: true });
  await screen.findByTestId("cli-github-waiting");
  expect(calls).toEqual([{}]);
  github.pending = [];
  github.repositories.push("team/service");
  refresh();
  expect(await screen.findByTestId("cli-setup-ready")).toHaveTextContent("team/service");
  expect(calls).toEqual([{}, { repository: "team/service" }]);
});

it("directs the member back to the CLI when the setup link expires", async () => {
  start({}, "", "expired");
  expect(await screen.findByTestId("cli-setup-expired")).toHaveTextContent("superplane workspace init");
});

it("rechecks the request when the member retries a failed access check", async () => {
  const { calls } = start({ repository: "acme/api" }, "", "setup_unavailable");
  await userEvent.click(await screen.findByRole("button", { name: "Try again" }));
  await screen.findByTestId("cli-setup-ready");
  expect(calls).toEqual([{}, {}]);
});
