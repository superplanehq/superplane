import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { IntakeDefaultOwnerField } from "./IntakeDefaultOwnerField";

vi.mock("@/hooks/useOrganizationData", () => ({
  useOrganizationUsers: () => ({
    data: [
      { metadata: { id: "alice" }, spec: { displayName: "Alice" } },
      { metadata: { id: "bob" }, spec: { displayName: "Bob" } },
    ],
    isLoading: false,
    isError: false,
  }),
}));
vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ currentUserId: "alice" }) }));

let eligibleMembers = [
  { userId: "alice", eligible: true },
  { userId: "bob", eligible: false },
];
let isPending = false;
let isError = false;
const refetch = vi.fn<() => Promise<{ isSuccess: boolean; data?: { members: typeof eligibleMembers } }>>();
vi.mock("@/hooks/useFactoryOwnerEligibility", () => ({
  useFactoryOwnerEligibility: () => ({
    data: { members: eligibleMembers },
    isPending,
    isError,
    refetch,
  }),
}));
vi.mock("../codex/CodexConnectionSetupDialog", () => ({
  CodexConnectionSetupDialog: ({ open, onConnected }: { open: boolean; onConnected?: () => Promise<void> }) =>
    open ? (
      <button type="button" onClick={() => void onConnected?.()}>
        Finish Codex sign-in
      </button>
    ) : null,
}));

describe("IntakeDefaultOwnerField", () => {
  beforeEach(() => {
    eligibleMembers = [
      { userId: "alice", eligible: true },
      { userId: "bob", eligible: false },
    ];
    isPending = false;
    isError = false;
    refetch.mockReset();
    refetch.mockResolvedValue({ isSuccess: true, data: { members: [{ userId: "alice", eligible: true }] } });
  });

  it("requires a connected new owner and preserves a disconnected saved owner", async () => {
    const onChange = vi.fn();
    const { rerender } = render(
      <IntakeDefaultOwnerField organizationId="org" factoryId="factory" value="" required onChange={onChange} />,
    );
    fireEvent.click(screen.getByRole("combobox", { name: /Default task owner/ }));
    expect(screen.queryByRole("option", { name: "Bob" })).not.toBeInTheDocument();
    expect(screen.queryByRole("option", { name: "No owner" })).not.toBeInTheDocument();
    fireEvent.click(await screen.findByRole("option", { name: "Alice" }));
    expect(onChange).toHaveBeenCalledWith("alice");
    rerender(
      <IntakeDefaultOwnerField organizationId="org" factoryId="factory" value="bob" required onChange={onChange} />,
    );
    expect(screen.getByRole("combobox", { name: /Default task owner/ })).toHaveTextContent("Bob");
    expect(screen.getByText("This owner must reconnect Codex before tasks can run.")).toBeInTheDocument();
    expect(onChange).toHaveBeenCalledTimes(1);
  });
  it("selects one member and clears an unavailable member", async () => {
    const onChange = vi.fn();
    const { rerender } = render(<IntakeDefaultOwnerField organizationId="org" value="" onChange={onChange} />);
    fireEvent.click(screen.getByRole("button", { name: "Default task owner" }));
    fireEvent.click(await screen.findByRole("option", { name: "Alice" }));
    expect(onChange).toHaveBeenCalledWith("alice");
    await waitFor(() => expect(screen.queryByRole("option", { name: "Alice" })).not.toBeInTheDocument());

    rerender(<IntakeDefaultOwnerField organizationId="org" value="removed" onChange={onChange} />);
    expect(screen.getByRole("button", { name: "Default task owner" })).toHaveTextContent("Unavailable member");
    fireEvent.click(screen.getByRole("button", { name: "Default task owner" }));
    fireEvent.click(await screen.findByRole("option", { name: "No owner" }));
    expect(onChange).toHaveBeenLastCalledWith("");
  });
  it.each([{ members: [] }, { members: [{ userId: "bob", eligible: false }] }])(
    "disables the empty owner picker and connects the signed-in member (%j)",
    async ({ members }) => {
      eligibleMembers = members;
      const onChange = vi.fn();
      const { rerender } = render(
        <IntakeDefaultOwnerField organizationId="org" factoryId="factory" value="" required onChange={onChange} />,
      );
      expect(screen.getByRole("combobox", { name: /Default task owner/ })).toBeDisabled();
      expect(screen.getByText("No members have ChatGPT connected.")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Connect Codex" }));
      fireEvent.click(await screen.findByRole("button", { name: "Finish Codex sign-in" }));
      await waitFor(() => expect(onChange).toHaveBeenCalledWith("alice"));
      await waitFor(() =>
        expect(screen.queryByRole("button", { name: "Finish Codex sign-in" })).not.toBeInTheDocument(),
      );
      eligibleMembers = [{ userId: "alice", eligible: true }];
      rerender(
        <IntakeDefaultOwnerField organizationId="org" factoryId="factory" value="alice" required onChange={onChange} />,
      );
      expect(screen.getByRole("combobox", { name: /Default task owner/ })).toBeEnabled();
      expect(screen.getByRole("combobox", { name: /Default task owner/ })).toHaveTextContent("Alice");
      expect(screen.queryByText("No members have ChatGPT connected.")).not.toBeInTheDocument();
    },
  );

  it.each([false, true])(
    "keeps the saved owner when reconnect does not confirm eligibility (success: %s)",
    async (success) => {
      eligibleMembers = [{ userId: "bob", eligible: true }];
      refetch.mockResolvedValue({ isSuccess: success, data: { members: [{ userId: "alice", eligible: !success }] } });
      const onChange = vi.fn();
      render(
        <IntakeDefaultOwnerField organizationId="org" factoryId="factory" value="bob" required onChange={onChange} />,
      );
      fireEvent.click(screen.getByRole("button", { name: "Connect Codex" }));
      fireEvent.click(await screen.findByRole("button", { name: "Finish Codex sign-in" }));
      await waitFor(() =>
        expect(screen.queryByRole("button", { name: "Finish Codex sign-in" })).not.toBeInTheDocument(),
      );
      expect(onChange).not.toHaveBeenCalled();
      expect(screen.getByRole("combobox", { name: /Default task owner/ })).toHaveTextContent("Bob");
      expect(screen.getByRole("button", { name: "Connect Codex" })).toBeEnabled();
    },
  );

  it.each([
    { pending: true, error: false, value: "removed" },
    { pending: true, error: false, value: "bob" },
    { pending: false, error: true, value: "removed" },
    { pending: false, error: true, value: "bob" },
  ])("preserves independent owner notices while eligibility is unavailable (%j)", ({ pending, error, value }) => {
    isPending = pending;
    isError = error;
    eligibleMembers = value === "bob" ? [{ userId: "bob", eligible: false }] : [];
    const onChange = vi.fn();
    render(
      <IntakeDefaultOwnerField organizationId="org" factoryId="factory" value={value} required onChange={onChange} />,
    );

    expect(screen.getByRole("combobox", { name: /Default task owner/ })).toBeDisabled();
    expect(screen.queryByText("No members have ChatGPT connected.")).not.toBeInTheDocument();
    if (error) {
      expect(screen.getByRole("alert")).toHaveTextContent("SuperPlane could not load connected members.");
    } else {
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    }
    const reconnectNotice = screen.queryByText("This owner must reconnect Codex before tasks can run.");
    if (value === "bob") {
      expect(reconnectNotice).toBeInTheDocument();
    } else {
      expect(reconnectNotice).not.toBeInTheDocument();
    }
    expect(onChange).not.toHaveBeenCalled();
  });

  it("retries eligibility and updates notices without changing the saved owner", () => {
    isError = true;
    eligibleMembers = [{ userId: "bob", eligible: false }];
    const onChange = vi.fn();
    const { rerender } = render(
      <IntakeDefaultOwnerField organizationId="org" factoryId="factory" value="bob" required onChange={onChange} />,
    );

    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(refetch).toHaveBeenCalledTimes(1);

    isError = false;
    eligibleMembers = [{ userId: "bob", eligible: true }];
    rerender(
      <IntakeDefaultOwnerField organizationId="org" factoryId="factory" value="bob" required onChange={onChange} />,
    );
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.queryByText("This owner must reconnect Codex before tasks can run.")).not.toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: /Default task owner/ })).toBeEnabled();
    expect(screen.getByRole("combobox", { name: /Default task owner/ })).toHaveTextContent("Bob");
    expect(onChange).not.toHaveBeenCalled();
  });
});
