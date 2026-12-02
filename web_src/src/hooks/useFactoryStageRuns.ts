import {
  factoriesDescribeFactoryStageRun,
  factoriesListFactoryStageRuns,
  factoriesListFactoryStageRunSummaries,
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

export function stageRunQuery(organizationId: string, factoryId: string, runId: string) {
  return {
    queryKey: [...factoryStageRunsKey(organizationId, factoryId), "run", runId],
    queryFn: async () => {
      const response = await factoriesDescribeFactoryStageRun(
        withOrganizationHeader({ organizationId, path: { factoryId, runId } }),
      );
      return response.data?.run ?? null;
    },
    enabled: Boolean(organizationId && factoryId && runId),
  };
}

export function useFactoryStageRun(organizationId: string, factoryId: string, runId: string) {
  return useQuery(stageRunQuery(organizationId, factoryId, runId));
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
