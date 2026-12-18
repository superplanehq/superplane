import type { FactoriesFactory } from "@/api-client";

import { latestBacklogAnalysisRun, type BacklogAnalysisRun } from "../lib/backlogAnalysis";
import { factoryPlanningEnabled } from "../pages/planningSettingsModel";
import type { SplitRunFixture } from "../pages/work-order-split-run/splitRunMocks";
import { useBacklogPlanningRunRefresh } from "../pages/work-order-split-run/useBacklogPlanningRunRefresh";

/**
 * Keeps Backlog run history fresh for a Planning draft. The phone page
 * reads the plan and failures from that history. Messages go through
 * TaskChatPanel, which uses the task chat API.
 */
export function useMobileRefineChat({
  organizationId,
  factoryId,
  factory,
  orderId,
  fixture,
  analysisRuns,
}: {
  organizationId: string;
  factoryId: string;
  factory?: FactoriesFactory | null;
  orderId: string;
  fixture: SplitRunFixture;
  analysisRuns: BacklogAnalysisRun[];
}): void {
  const refines = factoryPlanningEnabled(factory) && fixture.footer.kind === "draft";
  useBacklogPlanningRunRefresh({
    organizationId,
    factoryId,
    orderId,
    isDraft: refines,
    hasSession: false,
    latestRun: latestBacklogAnalysisRun(analysisRuns)?.run,
  });
}
