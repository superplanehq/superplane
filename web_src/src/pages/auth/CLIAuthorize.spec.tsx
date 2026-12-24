import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "bun:test";
import { MemoryRouter, Route, Routes } from "react-router";
import { CLIAuthorize } from "./CLIAuthorize";

const pendingApproval = {
  account_id: "account-1",
  email: "dev@example.com",
  requested_at: "2026-12-15T10:30:00Z",
  state: "pending",
};
const terminalCode = "ABCD-EFGH";

function renderApproval() {
  const queryClient = new QueryClient();
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={["/cli/authorize/request-1"]}>
        <Routes>
          <Route path="/cli/authorize/:requestId" element={<CLIAuthorize />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function approvalButton() {
  return screen.findByRole("button", { name: "Approve sign-in" });
}

describe("CLI browser approval", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("requires the terminal code and submits it for the displayed account", async () => {
    const fetchMock = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) =>
      Response.json({ ...pendingApproval, state: init?.method === "POST" ? "approved" : "pending" }),
    );
    vi.stubGlobal("fetch", fetchMock);
    renderApproval();

    const approve = await approvalButton();
    expect(approve).toBeDisabled();
    expect(screen.getByRole("link", { name: "SuperPlane home" }).getAttribute("href")).toBe("https://superplane.com");
    expect(screen.getByText("dev@example.com")).toBeInTheDocument();
    expect(screen.queryByText(/renews automatically/)).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Create an organization" })).not.toBeInTheDocument();

    const user = userEvent.setup();
    await user.type(screen.getByRole("textbox", { name: "Terminal code" }), ` ${terminalCode} `);
    expect(approve).toBeEnabled();
    await user.keyboard("{Enter}");

    expect(await screen.findByRole("heading", { name: "You are signed in." })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "SuperPlane home" }).getAttribute("href")).toBe("/");
    const decision = fetchMock.mock.calls.find(([, init]) => init?.method === "POST");
    expect(decision?.[0]).toBe("/account/cli/authorize/request-1");
    expect(JSON.parse(String(decision?.[1]?.body))).toEqual({
      decision: "approve",
      account_id: "account-1",
      user_code: terminalCode,
    });
  });

  it("discloses the renewal deadline before approval", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ ...pendingApproval, renewable: true })));
    renderApproval();

    expect(await screen.findByText(/sign in again after 180 days without renewal/i)).toBeVisible();
    expect(await approvalButton()).toBeDisabled();
  });

  it("links to the app when the sign-in request is already redeemed", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(Response.json({ ...pendingApproval, state: "redeemed" })));
    renderApproval();

    expect(await screen.findByRole("heading", { name: "You are signed in." })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "SuperPlane home" }).getAttribute("href")).toBe("/");
  });

  it("reloads the account after an account change and requires fresh terminal confirmation", async () => {
    const nextApproval = { ...pendingApproval, account_id: "account-2", email: "other@example.com" };
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(Response.json(pendingApproval))
      .mockResolvedValueOnce(Response.json({ error: "account_changed" }, { status: 409 }))
      .mockResolvedValueOnce(Response.json(nextApproval));
    vi.stubGlobal("fetch", fetchMock);
    renderApproval();

    const approve = await approvalButton();
    fireEvent.change(screen.getByRole("textbox", { name: "Terminal code" }), { target: { value: terminalCode } });
    fireEvent.click(approve);

    expect(await screen.findByText("other@example.com")).toBeInTheDocument();
    expect(await approvalButton()).toBeDisabled();
    expect(screen.getByRole("textbox", { name: "Terminal code" })).toHaveValue("");
  });

  it("lets the user correct an invalid terminal code", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(Response.json(pendingApproval))
      .mockResolvedValueOnce(Response.json({ error: "invalid_user_code" }, { status: 400 }))
      .mockResolvedValueOnce(Response.json({ ...pendingApproval, state: "approved" }));
    vi.stubGlobal("fetch", fetchMock);
    renderApproval();

    const approve = await approvalButton();
    const code = screen.getByRole("textbox", { name: "Terminal code" });
    fireEvent.change(code, { target: { value: "XXXX-YYYY" } });
    fireEvent.click(approve);
    expect(await screen.findByRole("alert")).toHaveTextContent("Check your terminal and try again.");

    fireEvent.change(code, { target: { value: terminalCode } });
    fireEvent.click(approve);
    expect(await screen.findByRole("heading", { name: "You are signed in." })).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledTimes(3);
  });

  it.each([
    ["expired_token", 404],
    ["request_closed", 409],
  ] as const)("closes the form if the server returns %s during a decision", async (error, status) => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(Response.json(pendingApproval))
      .mockResolvedValueOnce(Response.json({ error }, { status }));
    vi.stubGlobal("fetch", fetchMock);
    renderApproval();

    fireEvent.click(await screen.findByRole("button", { name: "Deny sign-in" }));

    expect(await screen.findByRole("heading", { name: "CLI sign-in ended" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Deny sign-in" })).not.toBeInTheDocument();
    const decision = fetchMock.mock.calls[1]?.[1] as RequestInit | undefined;
    expect(JSON.parse(String(decision?.body))).toEqual({ decision: "deny", account_id: "account-1" });
  });
});
