import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "bun:test";

import type { MeClaudeConnection } from "@/api-client";
import { claudeSignInPhase } from "./claudeConnectionState";
import { ClaudeSignIn } from "./ClaudeSignIn";
import { ClaudeConnectionDialog } from "./ClaudeConnectionDialog";
import type { ClaudeConnection } from "./useClaudeConnection";

function mutation() {
  return { mutate: vi.fn(), isPending: false, isError: false, error: null };
}

function fakeClaude(connection: MeClaudeConnection | undefined, submitting = false) {
  return {
    query: { data: connection, isLoading: false, isError: false },
    start: mutation(),
    submitCode: { ...mutation(), isPending: submitting },
    cancel: mutation(),
    disconnect: mutation(),
  } as unknown as ClaudeConnection & { submitCode: { mutate: ReturnType<typeof vi.fn> } };
}

describe("claudeSignInPhase", () => {
  it("follows the runner sign-in", () => {
    expect(claudeSignInPhase(undefined)).toBe("start");
    expect(claudeSignInPhase({ status: "pending" })).toBe("starting");
    expect(claudeSignInPhase({ status: "pending", authorizeUrl: "https://claude.ai/oauth/authorize?x" })).toBe("code");
    expect(claudeSignInPhase({ status: "pending", authorizeUrl: "https://claude.ai/x", codeSubmitted: true })).toBe(
      "verifying",
    );
    expect(claudeSignInPhase({ status: "ready" })).toBe("ready");
    expect(claudeSignInPhase({ status: "reconnect_required" })).toBe("start");
  });
});

describe("ClaudeSignIn", () => {
  it("opens the sign-in link and submits the pasted code", async () => {
    const claude = fakeClaude({ status: "pending", authorizeUrl: "https://claude.ai/oauth/authorize?abc" });
    render(<ClaudeSignIn claude={claude} />);

    const link = screen.getByRole("link", { name: /open claude/i });
    expect(link.getAttribute("href")).toBe("https://claude.ai/oauth/authorize?abc");
    expect(link.getAttribute("target")).toBe("_blank");

    await userEvent.type(screen.getByLabelText("Code from Claude"), "  code#state ");
    await userEvent.click(screen.getByRole("button", { name: "Submit code" }));
    expect(claude.submitCode.mutate).toHaveBeenCalledWith("code#state", expect.anything());
  });

  it("shows a sign-in error with a retry", () => {
    const claude = fakeClaude({ status: "disconnected", error: "Claude did not accept the code." });
    render(<ClaudeSignIn claude={claude} />);
    expect(screen.getByRole("alert").textContent).toContain("did not accept the code");
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  });

  it("keeps sign-in open while the submitted code is in flight", async () => {
    const claude = fakeClaude({ status: "pending", authorizeUrl: "https://claude.ai/oauth/authorize?abc" }, true);
    const onOpenChange = vi.fn();
    render(<ClaudeConnectionDialog claude={claude} open onOpenChange={onOpenChange} />);
    expect(screen.getByRole("button", { name: "Cancel sign-in" })).toBeDisabled();
    await userEvent.keyboard("{Escape}");
    expect(onOpenChange).not.toHaveBeenCalled();
  });
});
