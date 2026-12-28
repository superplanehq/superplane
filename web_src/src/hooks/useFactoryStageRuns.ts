import {
  factoriesDescribeFactoryStageRun,
  factoriesListFactoryStageRuns,
  factoriesListFactoryStageRunSummaries,
  type FactoriesFactoryStageRun,
} from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";

export const factoryStageRunsKey = (organizationId: string, factoryId: string) =>
  ["factory-stage-runs", organizationId, factoryId] as const;

export function useFactoryStageRunSummaries(organizationId: string, factoryId: string, lineId?: string) {
  return useQuery({
    queryKey: [...factoryStageRunsKey(organizationId, factoryId), "summary", lineId],
    queryFn: async () => {
      const response = await factoriesListFactoryStageRunSummaries(
        withOrganizationHeader({ organizationId, path: { factoryId }, query: { lineId } }),
      );
      return response.data;
    },
    enabled: Boolean(organizationId && factoryId),
    refetchOnWindowFocus: true,
  });
}

export function stageRunQuery(organizationId: string, factoryId: string, runId: string, exactRun = false) {
  return {
    queryKey: [...factoryStageRunsKey(organizationId, factoryId), "run", runId, exactRun],
    queryFn: async () => {
      const response = await factoriesDescribeFactoryStageRun(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, runId },
          query: exactRun ? { exactRun } : undefined,
          throwOnError: exactRun,
        }),
      );
      return response.data?.run ?? null;
    },
    enabled: Boolean(organizationId && factoryId && runId),
  };
}

export function useFactoryStageRun(organizationId: string, factoryId: string, runId: string, exactRun = false) {
  return useQuery({
    ...stageRunQuery(organizationId, factoryId, runId, exactRun),
    refetchInterval: ({ state: { data } }) => (exactRun && data && isActiveStageRun(data) ? 3000 : false),
  });
}

const ACTIVE_TASK_RUN_STATUSES = new Set(["queued", "running", "cancelling"]);

export function isActiveStageRun(run: FactoriesFactoryStageRun) {
  return ACTIVE_TASK_RUN_STATUSES.has(run.status ?? "");
}

function runStartedAt(run: FactoriesFactoryStageRun) {
  return Date.parse(run.run?.createdAt ?? "") || 0;
}

const TASK_RUN_PAGE_SIZE = 100;
const MAX_TASK_RUN_PAGES = 10;

async function listTaskRuns(organizationId: string, factoryId: string, workOrderId: string) {
  const runs: FactoriesFactoryStageRun[] = [];
  let cursor = "";
  for (let page = 0; page < MAX_TASK_RUN_PAGES; page++) {
    const response = await factoriesListFactoryStageRuns(
      withOrganizationHeader({
        organizationId,
        path: { factoryId },
        query: { workOrderId, cursor, limit: TASK_RUN_PAGE_SIZE },
        throwOnError: true,
      }),
    );
    runs.push(...(response.data?.runs ?? []));
    cursor = response.data?.nextCursor ?? "";
    if (!cursor) break;
  }
  return runs.sort((a, b) => runStartedAt(a) - runStartedAt(b));
}

// Automation runs that belong to one task, oldest first. Line steps and
// planning sessions are excluded on the server.
export function useTaskRuns(organizationId: string, factoryId: string, workOrderId: string, canReadRuns: boolean) {
  return useQuery({
    queryKey: [...factoryStageRunsKey(organizationId, factoryId), "task", workOrderId],
    queryFn: () => listTaskRuns(organizationId, factoryId, workOrderId),
    enabled: canReadRuns && Boolean(organizationId && factoryId && workOrderId),
    refetchInterval: (query) => (query.state.data?.some(isActiveStageRun) ? 3000 : 15000),
    refetchOnWindowFocus: true,
  });
}

export function useFactoryStageRunHistory(
  organizationId: string,
  factoryId: string,
  filters: { stageKey: string; lineId?: string; status: string; automationId?: string; search: string },
) {
  return useInfiniteQuery({
    queryKey: [...factoryStageRunsKey(organizationId, factoryId), "history", filters],
    initialPageParam: "",
    queryFn: async ({ pageParam }) => {
      const response = await factoriesListFactoryStageRuns(
        withOrganizationHeader({
          organizationId,
          path: { factoryId },
          query: { ...filters, cursor: pageParam, limit: 50 },
        }),
      );
      return response.data;
    },
    getNextPageParam: (page) => page?.nextCursor || undefined,
    enabled: Boolean(organizationId && factoryId && filters.stageKey),
  });
}
