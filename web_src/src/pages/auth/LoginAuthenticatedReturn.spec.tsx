import { render, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

import { Login } from "./Login";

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
    window.location.href = previousURL;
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
