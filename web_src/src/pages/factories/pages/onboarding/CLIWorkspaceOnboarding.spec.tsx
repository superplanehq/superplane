import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "bun:test";
import { MemoryRouter, Route, Routes } from "react-router";
import type { ReactNode } from "react";
import { CLIWorkspaceOnboarding } from "./CLIWorkspaceOnboarding";

const github = vi.hoisted(() => ({ identity: undefined as { login: string } | undefined }));
const billing = vi.hoisted(() => ({ subscriptionStatus: undefined as string | undefined }));
vi.mock("./useGitHubOnboarding", () => ({
  useGitHubInstallationChecks: () => undefined,
  useGitHubOnboarding: () => ({
    data: {
      providerConfigured: true,
      accountConnectionRequired: true,
      identity: github.identity,
      repositories: [{ fullName: "acme/api" }],
    },
  }),
}));
vi.mock("@/contexts/PermissionsProvider", () => ({
  PermissionsProvider: ({ children }: { children: ReactNode }) => children,
}));
vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({ canAct: () => true, isLoading: false }),
}));
vi.mock("@/hooks/useOrganizationBilling", () => ({
  useOrganizationBilling: () => ({
    isSuccess: true,
    data: {
      billingEnabled: true,
      hasPaymentMethod: true,
      planCategory: billing.subscriptionStatus ? "free" : "paid",
      polarSubscriptionStatus: billing.subscriptionStatus,
      availablePlans: [{ key: "pay_as_you_go" }],
    },
    refetch: async () => undefined,
  }),
}));
vi.mock("@/contexts/useAccount", () => ({
  useAccount: () => ({ account: { email: "member@example.com" }, refreshAccount: async () => undefined }),
}));
vi.mock("./onboardingCardPlan", () => ({ resumeOnboardingPlan: async () => false }));

const originalFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = originalFetch;
  github.identity = undefined;
  billing.subscriptionStatus = undefined;
  window.history.replaceState(null, "", "/");
});

function start(state: Record<string, unknown>, search = "") {
  const calls: unknown[] = [];
  const path = "/cli/workspace-onboarding/request";
  window.history.replaceState(null, "", path + search);
  globalThis.fetch = vi.fn(async (url: string, init: RequestInit) => {
    expect(url).toBe("/account/cli/workspace-onboarding/request");
    const body = JSON.parse(String(init.body));
    calls.push(body);
    return Response.json({
      organization_id: "org",
      status: calls.length === 1 ? "pending" : body.cancel ? "cancelled" : "ready",
      ...state,
    });
  }) as unknown as typeof fetch;
  render(
    <MemoryRouter initialEntries={[path + search]}>
      <Routes>
        <Route path="/cli/workspace-onboarding/:requestId" element={<CLIWorkspaceOnboarding />} />
      </Routes>
    </MemoryRouter>,
  );
  return calls;
}

it("lets a member cancel before connecting GitHub", async () => {
  const calls = start({ repository_access_required: true });
  await screen.findByTestId("first-run-connect-github");
  await userEvent.click(screen.getByRole("button", { name: "Cancel setup" }));
  await screen.findByTestId("cli-setup-cancelled");
  expect(calls[1]).toEqual({ cancel: true });
});

it("uses the repository selected after GitHub returns", async () => {
  github.identity = { login: "member" };
  const calls = start({}, "?githubConnected=1");
  await userEvent.click(await screen.findByTestId("first-run-github-use-acme"));
  await userEvent.click(screen.getByRole("option", { name: /acme\/api/ }));
  await userEvent.click(screen.getByTestId("first-run-continue-to-tickets"));
  await screen.findByTestId("cli-setup-ready");
  expect(calls[1]).toEqual({ repository: "acme/api" });
});

it("rechecks billing after checkout without asking for a repository", async () => {
  const calls = start({ repository: "acme/api", billing_required: true }, "?card_setup=1&plan=pay_as_you_go");
  await screen.findByTestId("cli-setup-ready");
  expect(calls).toHaveLength(2);
  expect(screen.queryByTestId("first-run-connect-github")).toBeNull();
});

it.each(["paused", "past_due"])("lets an admin fix a %s subscription and recheck billing", async (status) => {
  billing.subscriptionStatus = status;
  const calls = start({ repository: "acme/api", billing_required: true });

  const billingLink = await screen.findByRole("link", { name: /open billing settings/i });
  expect(billingLink).toHaveAttribute("href", "/org/organization/billing");
  expect(billingLink).toHaveAttribute("target", "_blank");
  await userEvent.click(screen.getByRole("button", { name: "Check billing" }));
  await screen.findByRole("heading", { name: "Return to your terminal" });
  expect(calls).toEqual([{}, {}]);
});
