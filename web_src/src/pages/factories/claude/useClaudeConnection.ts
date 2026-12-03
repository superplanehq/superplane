import {
  meCancelClaudeConnection,
  meDescribeClaudeConnection,
  meDisconnectClaudeConnection,
  meStartClaudeConnection,
  meSubmitClaudeConnectionCode,
  type MeClaudeConnection,
} from "@/api-client";
import { usePermissions } from "@/contexts/usePermissions";
import { getApiErrorMessage } from "@/lib/errors";
import { showErrorToast } from "@/lib/toast";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

export function claudeConnectionKey(organizationId: string, memberId = "") {
  return ["claude-connection", organizationId, memberId] as const;
}

/** Sign-in runs on a runner, so the page polls until the runner finishes. */
export function claudeSignInActive(connection: MeClaudeConnection | undefined): boolean {
  return connection?.status === "pending";
}

export function claudeConnectionReady(connection: MeClaudeConnection | undefined): boolean {
  return connection?.status === "ready";
}

const REQUEST_TIMEOUT_MS = 15000;

export function useClaudeConnection(organizationId: string, enabled = true) {
  const { currentUserId } = usePermissions();
  const queryClient = useQueryClient();
  const queryKey = claudeConnectionKey(organizationId, currentUserId);

  const query = useQuery({
    queryKey,
    enabled: enabled && Boolean(organizationId),
    queryFn: async ({ signal }) => {
      const response = await meDescribeClaudeConnection(
        withOrganizationHeader({
          organizationId,
          signal: AbortSignal.any([signal, AbortSignal.timeout(REQUEST_TIMEOUT_MS)]),
        }),
      );
      return response.data?.connection;
    },
    refetchInterval: (current) =>
      current.state.status === "error" || claudeSignInActive(current.state.data) ? 2000 : false,
    refetchIntervalInBackground: true,
  });

  const store = (connection: MeClaudeConnection | undefined) => {
    if (connection) queryClient.setQueryData(queryKey, connection);
  };
  const refresh = () => queryClient.invalidateQueries({ queryKey });

  const start = useMutation({
    mutationFn: async () => {
      const response = await meStartClaudeConnection(
        withOrganizationHeader({ organizationId, body: {}, signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS) }),
      );
      return response.data?.connection;
    },
    onSuccess: store,
    onSettled: refresh,
    onError: (error) =>
      showErrorToast(getApiErrorMessage(error, "SuperPlane could not start Claude sign-in. Try again.")),
  });

  const submitCode = useMutation({
    mutationFn: async (code: string) => {
      const response = await meSubmitClaudeConnectionCode(
        withOrganizationHeader({ organizationId, body: { code }, signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS) }),
      );
      return response.data?.connection;
    },
    onSuccess: store,
    onSettled: refresh,
  });

  const cancel = useMutation({
    mutationFn: async () => {
      const response = await meCancelClaudeConnection(
        withOrganizationHeader({ organizationId, body: {}, signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS) }),
      );
      return response.data?.connection;
    },
    onSuccess: store,
    onSettled: refresh,
    onError: () => showErrorToast("SuperPlane could not cancel Claude sign-in. Try again."),
  });

  const disconnect = useMutation({
    mutationFn: async () => {
      const response = await meDisconnectClaudeConnection(withOrganizationHeader({ organizationId }));
      return response.data?.connection;
    },
    onSuccess: store,
    onSettled: refresh,
    onError: () => showErrorToast("SuperPlane could not disconnect Claude. Try again."),
  });

  return { query, start, submitCode, cancel, disconnect };
}

export type ClaudeConnection = ReturnType<typeof useClaudeConnection>;
