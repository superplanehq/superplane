import { usePermissions } from "@/contexts/usePermissions";
import { Navigate, useNavigate, useSearchParams } from "react-router";

import { useFactoriesLayout } from "../layout/factoriesLayoutContext";
import {
  factoryOverviewPath,
  factoryPublicBoardPath,
  firstFactoryLineId,
  workOrderDetailPath,
} from "../lib/factoryPagePaths";
import { LineBoardRouteSwitch } from "../mobile/MobileShellSwitch";
import { StageRunDialogs } from "./stageRuns/StageRunDialogs";

/**
 * Workspace index: the line board. A member without work-order access cannot
 * use the board, so the public board takes over at its line URL.
 */
export function FactoryBoardIndex({ taskDetail = false }: { taskDetail?: boolean }) {
  const { organizationId, routeSegment, factoryId, factory } = useFactoriesLayout();
  const { canAct, currentUserId, isLoading } = usePermissions();
  const [params] = useSearchParams();
  const navigate = useNavigate();

  if (isLoading) {
    return <div className="flex h-full min-h-0 w-full" data-testid="factory-board-loading" />;
  }

  if (!taskDetail && params.get("stageRunExact") && canAct("canvases", "read")) {
    return (
      <StageRunDialogs
        exactRunContext={{
          organizationId,
          factoryId,
          factoryKey: routeSegment,
          userId: currentUserId,
          stages: [],
          openTask: (task) => {
            if (task.number) navigate(workOrderDetailPath(organizationId, routeSegment, task.number));
          },
        }}
      />
    );
  }

  if (!taskDetail && !canAct("work_orders", "read")) {
    const lineId = firstFactoryLineId(factory);
    const pathname = lineId
      ? factoryPublicBoardPath(organizationId, routeSegment, lineId)
      : factoryOverviewPath(organizationId, routeSegment);
    return <Navigate to={{ pathname, search: "" }} replace />;
  }

  return <LineBoardRouteSwitch taskDetail={taskDetail} />;
}
