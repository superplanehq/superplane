import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "bun:test";
import { MemoryRouter, Route, Routes } from "react-router";
import { CLIAuthorize } from "./CLIAuthorize";

const organization = { id: "org-1", name: "Engineering", slug: "engineering" };
const pendingApproval = {
  account_id: "account-1",
  email: "dev@example.com",
  requested_at: "2026-12-15T10:30:00Z",
  organizations: [organization],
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

  it("requires the terminal code and submits it for the displayed account and organization", async () => {
    const fetchMock = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) =>
      Response.json({ ...pendingApproval, state: init?.method === "POST" ? "approved" : "pending" }),
    );
    vi.stubGlobal("fetch", fetchMock);
    renderApproval();

    const approve = await approvalButton();
    expect(approve).toBeDisabled();
    expect(screen.getByText("dev@example.com")).toBeInTheDocument();
    expect(screen.getByText(/Engineering \(engineering\)/)).toBeInTheDocument();

    const user = userEvent.setup();
    await user.type(screen.getByRole("textbox", { name: "Terminal code" }), ` ${terminalCode} `);
    expect(approve).toBeEnabled();
    await user.keyboard("{Enter}");

    expect(await screen.findByRole("heading", { name: "You are signed in." })).toBeInTheDocument();
    const decision = fetchMock.mock.calls.find(([, init]) => init?.method === "POST");
    expect(decision?.[0]).toBe("/account/cli/authorize/request-1");
    expect(JSON.parse(String(decision?.[1]?.body))).toEqual({
      decision: "approve",
      account_id: "account-1",
      organization_id: "org-1",
      user_code: terminalCode,
    });
  });

  it("offers browser recovery without approval when the account has no organizations", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => Response.json({ ...pendingApproval, organizations: [] })),
    );
    renderApproval();

    await screen.findByRole("button", { name: "Deny sign-in" });
    expect(screen.queryByRole("button", { name: "Approve sign-in" })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Create an organization" })).toHaveAttribute("href", "/onboarding");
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

  it("refreshes membership after the selected organization becomes unavailable", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(Response.json(pendingApproval))
      .mockResolvedValueOnce(Response.json({ error: "organization_unavailable" }, { status: 403 }))
      .mockResolvedValueOnce(Response.json({ ...pendingApproval, organizations: [] }));
    vi.stubGlobal("fetch", fetchMock);
    renderApproval();

    const approve = await approvalButton();
    fireEvent.change(screen.getByRole("textbox", { name: "Terminal code" }), { target: { value: terminalCode } });
    fireEvent.click(approve);

    expect(await screen.findByRole("link", { name: "Create an organization" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Approve sign-in" })).not.toBeInTheDocument();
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

  it("requires a fresh terminal request when loading the approval", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => Response.json({ error: "new_request_required" }, { status: 409 })),
    );
    renderApproval();

    expect(await screen.findByText(/Run superplane auth login again/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
  });

  it("requires a fresh terminal request if membership changed before approval", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(Response.json(pendingApproval))
      .mockResolvedValueOnce(Response.json({ error: "new_request_required" }, { status: 409 }));
    vi.stubGlobal("fetch", fetchMock);
    renderApproval();

    const approve = await approvalButton();
    fireEvent.change(screen.getByRole("textbox", { name: "Terminal code" }), { target: { value: terminalCode } });
    fireEvent.click(approve);

    expect(await screen.findByText(/Run superplane auth login again/)).toBeInTheDocument();
    expect(screen.queryByRole("textbox", { name: "Terminal code" })).not.toBeInTheDocument();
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
