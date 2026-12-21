import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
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
  ssoEnabled: false,
};

function renderLogin(path: string, mode: "login" | "signup") {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Login mode={mode} />
    </MemoryRouter>,
  );
}

describe("Sign up terms disclosure", () => {
  beforeEach(() => {
    authConfig.signupEnabled = true;
    authConfig.signupsBlockedByEnvironment = false;
    vi.restoreAllMocks();
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        if (String(input) === "/auth/config") {
          return { ok: true, json: async () => authConfig } as Response;
        }
        throw new Error(`unexpected fetch ${input}`);
      }),
    );
  });

  it("shows the terms disclosure in direct sign-up mode", async () => {
    renderLogin("/signup", "signup");
    await screen.findByRole("heading", { name: "Create your account" });
    expect(screen.getByText(/By creating an account, you agree to the/)).toBeInTheDocument();
    const tosLink = screen.getByRole("link", { name: "Terms of Service" });
    expect(tosLink).toHaveAttribute("href", "https://superplane.com/terms/");
    expect(tosLink).toHaveAttribute("target", "_blank");
    expect(tosLink).toHaveAttribute("rel", "noopener noreferrer");
    const privacyLink = screen.getByRole("link", { name: "Privacy Policy" });
    expect(privacyLink).toHaveAttribute("href", "https://superplane.com/privacy/");
    expect(privacyLink).toHaveAttribute("target", "_blank");
    expect(privacyLink).toHaveAttribute("rel", "noopener noreferrer");
  });

  it("hides the terms disclosure on the normal login screen", async () => {
    renderLogin("/login", "login");
    await screen.findByRole("heading", { name: "Welcome to SuperPlane" });
    expect(screen.queryByText(/By creating an account, you agree to the/)).not.toBeInTheDocument();
  });

  it("hides the terms disclosure when signups are closed", async () => {
    authConfig.signupEnabled = false;
    authConfig.signupsBlockedByEnvironment = true;
    renderLogin("/signup", "signup");
    await screen.findByRole("heading", { name: "Signups are closed" });
    expect(screen.queryByText(/By creating an account, you agree to the/)).not.toBeInTheDocument();
  });

  it("hides the terms disclosure during config loading", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Promise(() => {})),
    );
    renderLogin("/signup", "signup");
    expect(screen.queryByText(/By creating an account, you agree to the/)).not.toBeInTheDocument();
  });
});
