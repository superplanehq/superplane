import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useLocation } from "react-router";
import {
  organizationsListManagedRunnerFleets,
  organizationsDescribeRunnerFleet,
  organizationsGetRunnerFleetCapacity,
  organizationsListFleetRunners,
} from "@/api-client";
import { usePermissions } from "@/contexts/usePermissions";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

export const organizationFleetKeys = {
  all: (organizationId: string) => ["organization-fleet-management", organizationId] as const,
};
const activeQuery = { staleTime: 0, gcTime: 0, refetchInterval: 5000, retry: false } as const;

export function useOrganizationFleetAccess(organizationId: string) {
  const { pathname } = useLocation();
  const active = pathname.split("/").includes("fleets");
  const { hasPermission, canAct, isLoading } = usePermissions();
  const readable = !isLoading && hasPermission("org", "read");
  const catalog = useQuery({
    ...activeQuery,
    refetchInterval: active ? 5000 : false,
    queryKey: [...organizationFleetKeys.all(organizationId), "catalog"],
    enabled: !!organizationId && readable,
    queryFn: async ({ signal }) => {
      const response = await organizationsListManagedRunnerFleets(
        withOrganizationHeader({ organizationId, path: { id: organizationId }, signal }),
      );
      return { fleets: response.data.fleets ?? [], runnerAccessEnabled: response.data.runnerAccessEnabled };
    },
  });
  const enabled = catalog.isSuccess && catalog.data.runnerAccessEnabled === true;
  return {
    catalog,
    canConfigure: canAct("org", "update") && enabled,
    canManageRunners: canAct("org", "update"),
    showNavigation: readable && (enabled || (catalog.data?.fleets.length ?? 0) > 0),
  };
}

export function useOrganizationFleet(organizationId: string, fleetId: string) {
  return useQuery({
    ...activeQuery,
    queryKey: [...organizationFleetKeys.all(organizationId), fleetId, "detail"],
    queryFn: async ({ signal }) => {
      const response = await organizationsDescribeRunnerFleet(
        withOrganizationHeader({ organizationId, path: { id: organizationId, fleetId }, signal }),
      );
      if (!response.data.fleet) throw new Error("Fleet unavailable");
      return response.data.fleet;
    },
  });
}

export function useOrganizationFleetCapacity(organizationId: string, fleetId: string) {
  return useQuery({
    ...activeQuery,
    queryKey: [...organizationFleetKeys.all(organizationId), fleetId, "capacity"],
    queryFn: async ({ signal }) => {
      const response = await organizationsGetRunnerFleetCapacity(
        withOrganizationHeader({ organizationId, path: { id: organizationId, fleetId }, signal }),
      );
      return response.data;
    },
  });
}

export function useOrganizationFleetRunners(organizationId: string, fleetId: string, state: string, afterId?: string) {
  return useQuery({
    ...activeQuery,
    queryKey: [...organizationFleetKeys.all(organizationId), fleetId, "runners", state, afterId],
    queryFn: async ({ signal }) => {
      const response = await organizationsListFleetRunners(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId },
          query: { fleetId, states: [state], limit: 50, afterId },
          signal,
        }),
      );
      return response.data;
    },
  });
}

export function useRefreshOrganizationFleets(organizationId: string) {
  const client = useQueryClient();
  return () => {
    void client.invalidateQueries({ queryKey: organizationFleetKeys.all(organizationId) });
  };
}
