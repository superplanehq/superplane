import type { FactoriesFactory } from "@/api-client";
import { isFactoryOnboardingComplete } from "../pages/onboarding/onboardingStatus";
import {
  factoryHomePath,
  factoryPublicBoardPath,
  firstFactoryLineId,
  WORK_ORDER_LINE_SEARCH_PARAM,
} from "./factoryPagePaths";

/**
 * Mobile board column in view. Value is a column key (`backlog`, `phase-0`,
 * `verify`, `done`). Only the phone board reads it.
 */
export const BOARD_COLUMN_SEARCH_PARAM = "column";

export function boardColumnKeyFromSearch(search: string): string | null {
  const query = search.startsWith("?") ? search.slice(1) : search;
  return new URLSearchParams(query).get(BOARD_COLUMN_SEARCH_PARAM);
}

export function factoryLineBoardPath(
  organizationId: string,
  factoryKey: string,
  { lineId, firstLineId, columnKey }: { lineId?: string; firstLineId?: string; columnKey?: string },
) {
  const path = factoryHomePath(organizationId, factoryKey);
  const params = new URLSearchParams();
  if (lineId && lineId !== firstLineId) params.set(WORK_ORDER_LINE_SEARCH_PARAM, lineId);
  if (columnKey) params.set(BOARD_COLUMN_SEARCH_PARAM, columnKey);
  return params.size ? `${path}?${params}` : path;
}

export function taskRecoveryBoardPath(
  {
    organizationId,
    routeSegment,
    factory,
  }: { organizationId: string; routeSegment: string; factory: FactoriesFactory | null },
  lineId: string | undefined,
  { canReadTasks, columnKey }: { canReadTasks: boolean; columnKey?: string },
): string | undefined {
  if (!lineId || !factory?.lines?.some((line) => line.id === lineId)) return undefined;
  if (canReadTasks) {
    return factoryLineBoardPath(organizationId, routeSegment, {
      lineId,
      firstLineId: firstFactoryLineId(factory),
      columnKey,
    });
  }
  if (factory.public && isFactoryOnboardingComplete(factory)) {
    return factoryPublicBoardPath(organizationId, routeSegment, lineId);
  }
  return undefined;
}
