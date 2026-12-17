import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "bun:test";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { FactoryLineAccessGate } from "./FactoryLineAccessGate";

const mocks = vi.hoisted(() => ({ useAccount: vi.fn(), canAct: vi.fn() }));
vi.mock("@/contexts/useAccount", () => ({ useAccount: mocks.useAccount }));
vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ canAct: mocks.canAct, isLoading: false }) }));
vi.mock("@/hooks/useExperimentalFeature", () => ({ useExperimentalFeature: () => ({ has: () => true }) }));
vi.mock("./PublicFactoryBoardPage", () => ({ PublicFactoryBoardPage: () => <div>Public board</div> }));

function BoardLocation() {
  const { pathname, search } = useLocation();
  return <div>{pathname + search}</div>;
}

function openLineLink(signedIn: boolean, canReadWorkOrders: boolean) {
  mocks.useAccount.mockReturnValue({ account: signedIn ? { id: "member" } : null, loading: false });
  mocks.canAct.mockImplementation((resource: string) => resource !== "work_orders" || canReadWorkOrders);
  render(
    <MemoryRouter initialEntries={["/org/workspaces/pay/lines/second-line?column=done"]}>
      <Routes>
        <Route path=":organizationId/workspaces/:factoryKey/lines/:lineId" element={<FactoryLineAccessGate />} />
        <Route path=":organizationId/workspaces/:factoryKey" element={<BoardLocation />} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("FactoryLineAccessGate", () => {
  it("takes members who can read tasks to the same line on the workspace board", async () => {
    openLineLink(true, true);
    expect(await screen.findByText("/org/workspaces/pay?column=done&lineId=second-line")).toBeInTheDocument();
  });

  it.each([false, true])("keeps the public board for viewers without task access (signed in: %s)", (signedIn) => {
    openLineLink(signedIn, false);
    expect(screen.getByText("Public board")).toBeInTheDocument();
  });
});
