import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { meDescribeCursorConnection, meDisconnectCursorConnection, meStartCursorConnection } from "@/api-client";
import { getApiErrorMessage } from "@/lib/errors";
import { FEATURE_CURSOR_AGENT } from "@/lib/experimentalFeatures";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { useExperimentalFeature } from "./useExperimentalFeature";

export function useCursorConnection(organizationId: string, memberId: string | undefined, enabled: boolean) {
  const client = useQueryClient();
  const cursorEnabled = useExperimentalFeature(organizationId).has(FEATURE_CURSOR_AGENT);
  const canConnect = cursorEnabled && enabled && Boolean(memberId);
  const queryKey = ["cursor-connection", organizationId, memberId];
  const query = useQuery({
    queryKey,
    enabled: canConnect,
    queryFn: async ({ signal }) =>
      (await meDescribeCursorConnection(withOrganizationHeader({ organizationId, signal }))).data,
    refetchInterval: (query) => (query.state.data?.status === "pending" ? 2000 : false),
  });
  const status = query.data?.status;
  useEffect(() => {
    if (!canConnect || (status !== "connected" && status !== "disconnected")) return;
    void client.invalidateQueries({ queryKey: ["organizations", organizationId, "selectable-llm-models"] });
    void client.invalidateQueries({
      queryKey: ["factories", organizationId],
      predicate: (query) => query.queryKey[3] === "line-runner-models",
    });
  }, [canConnect, status, organizationId, memberId, client]);
  const update = useMutation({
    mutationFn: async (action: "connect" | "disconnect") => {
      if (action === "connect")
        return (await meStartCursorConnection(withOrganizationHeader({ organizationId, body: {} }))).data;
      return (await meDisconnectCursorConnection(withOrganizationHeader({ organizationId }))).data;
    },
    onSuccess: (connection) => client.setQueryData(queryKey, connection),
  });
  const connection = canConnect ? query.data : undefined;
  const error = update.error || query.error;
  return {
    ...connection,
    available: connection?.available === true,
    busy: update.isPending || query.isLoading,
    error: error ? getApiErrorMessage(error, "Unable to access your Cursor connection.") : undefined,
    update: (action: "connect" | "disconnect") => {
      if (canConnect) update.mutate(action);
    },
  };
}
