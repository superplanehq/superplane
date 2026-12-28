import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "bun:test";
import { useState } from "react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { FactoryLineAccessGate } from "./FactoryLineAccessGate";

const mocks = vi.hoisted(() => ({ useAccount: vi.fn(), canAct: vi.fn(), useFactories: vi.fn() }));
vi.mock("@/contexts/useAccount", () => ({ useAccount: mocks.useAccount }));
vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ canAct: mocks.canAct, isLoading: false }) }));
vi.mock("@/hooks/useExperimentalFeature", () => ({ useExperimentalFeature: () => ({ has: () => true }) }));
vi.mock("@/hooks/useFactoryData", () => ({
  useFactories: mocks.useFactories,
}));
vi.mock("./PublicFactoryBoardPage", () => ({ PublicFactoryBoardPage: () => <div>Public board</div> }));

function BoardLocation() {
  const { pathname, search } = useLocation();
  return <div>{pathname + search}</div>;
}

const workspaceList = { data: [{ id: "workspace-1", key: "NEW", urlId: "k7m2xqab" }] };

function openLineLink(signedIn: boolean, canReadWorkOrders: boolean) {
  mocks.useAccount.mockReturnValue({ account: signedIn ? { id: "member" } : null, loading: false });
  mocks.canAct.mockImplementation((resource: string) => resource !== "work_orders" || canReadWorkOrders);
  render(
    <MemoryRouter initialEntries={["/org/workspaces/NEW/lines/second-line?column=done"]}>
      <Routes>
        <Route path=":organizationId/workspaces/new" element={<div>Create workspace</div>} />
        <Route path=":organizationId/workspaces/:factoryKey/lines/:lineId" element={<FactoryLineAccessGate />} />
        <Route path=":organizationId/workspaces/:factoryKey" element={<BoardLocation />} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("FactoryLineAccessGate", () => {
  it("opens the canonical workspace board for a legacy key that matches the creation route", async () => {
    mocks.useFactories.mockReturnValue(workspaceList);
    openLineLink(true, true);
    expect(await screen.findByText("/org/workspaces/new-k7m2xqab?column=done&lineId=second-line")).toBeInTheDocument();
  });

  it("retries a failed workspace lookup without losing the saved line or column", async () => {
    mocks.useFactories.mockImplementation(function useRetriedWorkspaceList() {
      const [retried, setRetried] = useState(false);
      return retried ? workspaceList : { isError: true, refetch: () => setRetried(true) };
    });
    openLineLink(true, true);

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("/org/workspaces/new-k7m2xqab?column=done&lineId=second-line")).toBeInTheDocument();
  });

  it("does not report a missing workspace while a retry waits for the network", () => {
    mocks.useFactories.mockImplementation(function usePausedWorkspaceList() {
      const [retrying, setRetrying] = useState(false);
      return retrying ? { isPaused: true } : { isError: true, refetch: () => setRetrying(true) };
    });
    openLineLink(true, true);

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(screen.queryByRole("link", { name: "Back to workspaces" })).not.toBeInTheDocument();
  });

  it.each([false, true])("keeps the public board for viewers without task access (signed in: %s)", (signedIn) => {
    openLineLink(signedIn, false);
    expect(screen.getByText("Public board")).toBeInTheDocument();
  });
});
