import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import {
  DRAFT_WORK_ORDER,
  FACTORIES_ORGANIZATION_ID,
  PRIMARY_FACTORY_ID,
} from "../../__fixtures__/factoryPageResponses";
import { BacklogCustomRunCards } from "./BacklogCustomRunCards";
import { splitRunFixtureForWorkOrder } from "./splitRunMocks";
import { TaskRunsContext, type TaskRunsValue } from "./taskRuns/taskRunsContext";
import type { SplitRunFooterActions } from "./useSplitRunFooterActions";

const STAGE_BOARD: TaskRunsValue = {
  organizationId: FACTORIES_ORGANIZATION_ID,
  factoryId: PRIMARY_FACTORY_ID,
  runs: [],
  loadFailed: false,
  refreshing: false,
  canRetry: true,
  openRun: vi.fn(),
  runDetailsHref: () => undefined,
  refresh: async () => {},
};

const FOOTER_ACTIONS = { busy: false, handleStopAutomation: vi.fn() } as unknown as SplitRunFooterActions;

describe("BacklogCustomRunCards", () => {
  it("collapses the Backlog automations on the stage board until the user opens them", async () => {
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={new QueryClient()}>
        <TaskRunsContext.Provider value={STAGE_BOARD}>
          <BacklogCustomRunCards
            fixture={splitRunFixtureForWorkOrder(DRAFT_WORK_ORDER, { demoArtifacts: false, backlogCustomRuns: [] })}
            organizationId={FACTORIES_ORGANIZATION_ID}
            factoryId={PRIMARY_FACTORY_ID}
            orderId={DRAFT_WORK_ORDER.id}
            canUpdate
            footerActions={FOOTER_ACTIONS}
            manualCustomAutomations={[
              { id: "inspect-task", name: "Inspect task", columnKey: "backlog" },
              { id: "refresh-context", name: "Refresh context", columnKey: "backlog" },
            ]}
          />
        </TaskRunsContext.Provider>
      </QueryClientProvider>,
    );

    const backlog = screen.getByRole("region", { name: "Backlog automations" });
    const toggle = within(backlog).getByRole("button", { name: /Backlog automations/ });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(within(backlog).queryByRole("button", { name: "Run" })).not.toBeInTheDocument();

    await user.click(toggle);

    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(within(backlog).getAllByRole("button", { name: "Run" })).toHaveLength(2);
  });
});
