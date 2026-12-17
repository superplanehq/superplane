import { act, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

import { Login } from "./Login";
import { SSO_AUTH_ERROR_MESSAGES } from "./sso/messages";

const accountState = vi.hoisted(() => ({ account: null as { id: string } | null, loading: false }));

vi.mock("@/contexts/useAccount", () => ({
  useAccount: () => accountState,
}));

vi.mock("@/hooks/useReportPageReady", () => ({
  useReportPageReady: () => undefined,
}));

const authConfig = {
  providers: [] as string[],
  passwordLoginEnabled: false,
  signupEnabled: true,
  signupsBlockedByEnvironment: false,
  magicCodeEnabled: true,
  ssoEnabled: false,
};

function mockAuthConfig() {
  return {
    ok: true,
    json: async () => authConfig,
  } as Response;
}

describe("Login authenticated return", () => {
  let previousURL: string;

  beforeEach(() => {
    previousURL = window.location.href;
    accountState.account = { id: "account-1" };
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => mockAuthConfig()),
    );
  });

  afterEach(() => {
    accountState.account = null;
    accountState.loading = false;
    window.location.href = previousURL;
  });

  it("shows the CLI login form only after the login options and session resolve", async () => {
    accountState.account = null;
    accountState.loading = true;
    let resolveConfig!: (response: Response) => void;
    const pendingConfig = new Promise<Response>((resolve) => {
      resolveConfig = resolve;
    });
    vi.stubGlobal(
      "fetch",
      vi.fn(() => pendingConfig),
    );

    const page = () => (
      <MemoryRouter initialEntries={["/login?redirect=%2Fcli%2Fauthorize%2Frequest-1"]}>
        <Login />
      </MemoryRouter>
    );
    const { rerender } = render(page());

    expect(screen.queryByRole("heading", { name: "Welcome to SuperPlane" })).not.toBeInTheDocument();

    await act(async () => resolveConfig(mockAuthConfig()));

    expect(screen.queryByRole("button", { name: "Continue with email" })).not.toBeInTheDocument();

    accountState.loading = false;
    rerender(page());

    expect(screen.getByRole("button", { name: "Continue with email" })).toBeEnabled();
  });

  for (const code of ["sso_failed", "sso_access_denied"]) {
    it(`keeps a signed-in member on the ${code} page with a sign-out action`, async () => {
      const path = `/login?auth_error=${code}${code === "sso_access_denied" ? "&redirect=%2Facme%2Fworkspaces" : ""}`;
      window.location.href = path;
      render(
        <MemoryRouter initialEntries={[path]}>
          <Login />
        </MemoryRouter>,
      );

      expect(await screen.findByText(SSO_AUTH_ERROR_MESSAGES[code])).toBeInTheDocument();
      expect(window.location.pathname + window.location.search).toBe(path);
      expect(screen.getByRole("button", { name: "Sign out" })).toBeEnabled();
      expect(screen.getByRole("link", { name: "Try again" })).toHaveAttribute("href", "/");
      expect(screen.queryByPlaceholderText("you@example.com")).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /Continue with/ })).not.toBeInTheDocument();
      expect(screen.queryByRole("link", { name: "Sign up" })).not.toBeInTheDocument();
    });
  }

  it("redirects a signed-in member for a non-SSO error", async () => {
    window.location.href = "/login?auth_error=account_blocked";
    render(
      <MemoryRouter initialEntries={["/login?auth_error=account_blocked"]}>
        <Login />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(window.location.pathname + window.location.search).toBe("/");
    });
  });

  it("shows SSO errors to signed-out users without a sign-out action", async () => {
    accountState.account = null;
    render(
      <MemoryRouter initialEntries={["/login?auth_error=sso_failed"]}>
        <Login />
      </MemoryRouter>,
    );

    expect(await screen.findByText(SSO_AUTH_ERROR_MESSAGES.sso_failed)).toBeInTheDocument();
    expect(screen.getByPlaceholderText("you@example.com")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Continue with email" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Sign out" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Try again" })).not.toBeInTheDocument();
  });

  it("returns to the requested workspace path", async () => {
    render(
      <MemoryRouter initialEntries={["/login?redirect=%2Facme%2Fworkspaces%3Ftab%3Darchived"]}>
        <Login />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(window.location.pathname + window.location.search).toBe("/acme/workspaces?tab=archived");
    });
  });
});
