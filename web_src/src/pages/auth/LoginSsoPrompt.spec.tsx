import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Link, MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { Login } from "./Login";

vi.mock("@/contexts/useAccount", () => ({
  useAccount: () => ({ account: null, loading: false }),
}));

vi.mock("@/hooks/useReportPageReady", () => ({
  useReportPageReady: () => undefined,
}));

const authConfig = {
  providers: [] as string[],
  passwordLoginEnabled: true,
  signupEnabled: true,
  signupsBlockedByEnvironment: false,
  magicCodeEnabled: true,
  ssoEnabled: true,
};

function mockAuthConfig() {
  return {
    ok: true,
    json: async () => authConfig,
  } as Response;
}

function loginPath(redirect: string) {
  return `/login?redirect=${encodeURIComponent(redirect)}`;
}

function renderLogin(redirect?: string) {
  return render(
    <MemoryRouter initialEntries={[redirect ? loginPath(redirect) : "/login"]}>
      <Login />
      <Link to={loginPath("/other-org/settings")}>Change destination</Link>
    </MemoryRouter>,
  );
}

function discoverResponse() {
  return {
    ok: true,
    json: async () => ({ ssoAvailable: true, startUrl: "/auth/sso/1/start", required: false }),
  } as Response;
}

describe("Login SSO prompt", () => {
  beforeEach(() => {
    authConfig.magicCodeEnabled = true;
    authConfig.ssoEnabled = true;
    localStorage.clear();
    vi.restoreAllMocks();
  });

  for (const method of ["password", "magic code"]) {
    for (const prefix of ["invite", "invitations"]) {
      it(`uses ${method} without SSO discovery for /${prefix} links`, async () => {
        const magicCode = method === "magic code";
        authConfig.magicCodeEnabled = magicCode;
        const redirect = `/${prefix}/invalid-token?source=email#accept`;
        const authPath = magicCode ? "/auth/magic-code/request" : loginPath(redirect);
        const fetchMock = vi.fn(async (input: RequestInfo | URL, _init?: RequestInit) => {
          const url = String(input);
          if (url === "/auth/config") return mockAuthConfig();
          if (url === "/auth/sso/discover") return discoverResponse();
          if (url === authPath) return new Response(null, { status: magicCode ? 200 : 401 });
          throw new Error(`unexpected fetch ${url}`);
        });
        vi.stubGlobal("fetch", fetchMock);
        renderLogin(redirect);
        const user = userEvent.setup();
        await user.type(await screen.findByPlaceholderText(magicCode ? "you@example.com" : "Email"), "ada@a.example");
        if (!magicCode) await user.type(screen.getByPlaceholderText("Password"), "secret");
        await user.click(screen.getByRole("button", { name: magicCode ? "Continue with email" : "Log in" }));
        expect(
          await screen.findByText(magicCode ? "Check your email" : "Invalid email or password"),
        ).toBeInTheDocument();
        expect(fetchMock.mock.calls.map(([url]) => url)).toEqual(["/auth/config", authPath]);
        if (magicCode) {
          expect(new URLSearchParams(String(fetchMock.mock.lastCall?.[1]?.body)).get("redirect")).toBe(redirect);
        }
      });
    }

    it(`ignores pending discovery after the ${method} email changes`, async () => {
      authConfig.magicCodeEnabled = method === "magic code";
      const user = userEvent.setup();
      let finishDiscovery!: (response: Response) => void;
      const pendingDiscovery = new Promise<Response>((resolve) => {
        finishDiscovery = resolve;
      });
      const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url === "/auth/config") return mockAuthConfig();
        if (url === "/auth/sso/discover") return pendingDiscovery;
        throw new Error(`unexpected fetch ${url}`);
      });
      vi.stubGlobal("fetch", fetchMock);
      renderLogin();
      const email = await screen.findByPlaceholderText(method === "password" ? "Email" : "you@example.com");
      await user.type(email, "ada@a.example");
      if (method === "password") await user.type(screen.getByPlaceholderText("Password"), "secret");
      const submit = screen.getByRole("button", { name: method === "password" ? "Log in" : "Continue with email" });
      await user.click(submit);
      await waitFor(() => expect(fetchMock.mock.calls.some(([url]) => url === "/auth/sso/discover")).toBe(true));
      await user.clear(email);
      await user.type(email, "ada@b.example");
      await act(async () => finishDiscovery(discoverResponse()));
      await waitFor(() => expect(submit).not.toBeDisabled());
      expect(screen.queryByTestId("sso-organization-prompt")).not.toBeInTheDocument();
      expect(fetchMock.mock.calls.map(([url]) => String(url))).toEqual(["/auth/config", "/auth/sso/discover"]);
    });
  }

  it("ignores pending discovery after the destination changes", async () => {
    authConfig.magicCodeEnabled = false;
    let finishDiscovery!: (response: Response) => void;
    const pendingDiscovery = new Promise<Response>((resolve) => {
      finishDiscovery = resolve;
    });
    const fetchMock = vi.fn(async (input: RequestInfo | URL, _init?: RequestInit) => {
      const url = String(input);
      if (url === "/auth/config") return mockAuthConfig();
      if (url === "/auth/sso/discover") return pendingDiscovery;
      throw new Error(`unexpected fetch ${url}`);
    });
    vi.stubGlobal("fetch", fetchMock);
    renderLogin("/first-org/settings?tab=members#roles");
    const user = userEvent.setup();
    await user.type(await screen.findByPlaceholderText("Email"), "ada@a.example");
    await user.type(screen.getByPlaceholderText("Password"), "secret");
    const submit = screen.getByRole("button", { name: "Log in" });
    await user.click(submit);
    await waitFor(() => expect(fetchMock.mock.lastCall?.[0]).toBe("/auth/sso/discover"));
    const discoveryBody = fetchMock.mock.lastCall?.[1]?.body;
    await user.click(screen.getByRole("link", { name: "Change destination" }));
    await act(async () => finishDiscovery(discoverResponse()));
    expect(submit).not.toBeDisabled();
    expect(screen.queryByTestId("sso-organization-prompt")).not.toBeInTheDocument();
    expect(fetchMock.mock.calls.map(([url]) => url)).toEqual(["/auth/config", "/auth/sso/discover"]);
    expect(JSON.parse(String(discoveryBody))).toEqual({ email: "ada@a.example", destination: "/first-org/settings" });
  });

  it("drops the prompt when the password email changes", async () => {
    authConfig.magicCodeEnabled = false;
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url === "/auth/config") return mockAuthConfig();
        if (url === "/auth/sso/discover") return discoverResponse();
        throw new Error(`unexpected fetch ${url}`);
      }),
    );
    renderLogin();
    await user.type(await screen.findByPlaceholderText("Email"), "ada@a.example");
    await user.type(screen.getByPlaceholderText("Password"), "secret");
    await user.click(screen.getByRole("button", { name: "Log in" }));
    expect(await screen.findByText("Your organization uses SSO.")).toBeInTheDocument();
    await user.clear(screen.getByPlaceholderText("Email"));
    await user.type(screen.getByPlaceholderText("Email"), "ada@b.example");
    expect(screen.queryByText("Your organization uses SSO.")).not.toBeInTheDocument();
  });

  it("discovers SSO again after another method was chosen for a different email", async () => {
    authConfig.magicCodeEnabled = false;
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url === "/auth/config") return mockAuthConfig();
        if (url === "/auth/sso/discover") return discoverResponse();
        if (url === "/login") return { ok: false, status: 401, text: async () => "" } as Response;
        throw new Error(`unexpected fetch ${url}`);
      }),
    );
    renderLogin();
    await user.type(await screen.findByPlaceholderText("Email"), "ada@a.example");
    await user.type(screen.getByPlaceholderText("Password"), "secret");
    await user.click(screen.getByRole("button", { name: "Log in" }));
    expect(await screen.findByText("Your organization uses SSO.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Use another method" }));
    expect(await screen.findByText("Invalid email or password")).toBeInTheDocument();
    await user.clear(screen.getByPlaceholderText("Email"));
    await user.type(screen.getByPlaceholderText("Email"), "ada@b.example");
    await user.click(screen.getByRole("button", { name: "Log in" }));
    expect(await screen.findByText("Your organization uses SSO.")).toBeInTheDocument();
  });

  it("drops the prompt when the magic code email changes", async () => {
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url === "/auth/config") return mockAuthConfig();
        if (url === "/auth/sso/discover") return discoverResponse();
        throw new Error(`unexpected fetch ${url}`);
      }),
    );
    renderLogin();
    await user.type(await screen.findByPlaceholderText("you@example.com"), "ada@a.example");
    await user.click(screen.getByRole("button", { name: "Continue with email" }));
    expect(await screen.findByText("Your organization uses SSO.")).toBeInTheDocument();
    await user.clear(screen.getByPlaceholderText("you@example.com"));
    await user.type(screen.getByPlaceholderText("you@example.com"), "ada@b.example");
    expect(screen.queryByText("Your organization uses SSO.")).not.toBeInTheDocument();
  });

  it("shows an unverified email message from the login URL", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => mockAuthConfig()),
    );
    render(
      <MemoryRouter initialEntries={["/login?auth_error=sso_email_unverified"]}>
        <Login />
      </MemoryRouter>,
    );
    expect(
      await screen.findByText(
        "Your identity provider did not confirm your email address. Ask your administrator to check the SSO setup.",
      ),
    ).toBeInTheDocument();
  });
});
