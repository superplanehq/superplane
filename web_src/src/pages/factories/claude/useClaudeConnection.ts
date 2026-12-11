import {
  meCancelClaudeConnection,
  meDescribeClaudeConnection,
  meDisconnectClaudeConnection,
  meStartClaudeConnection,
  meSubmitClaudeConnectionCode,
  type MeClaudeConnection,
} from "@/api-client";
import { useEffect, useRef } from "react";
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
  return connection?.status === "ready" && connection.eligible !== false;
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
    refetchInterval: ({ state: { data } }) => (data?.activeTaskId || claudeSignInActive(data) ? 2000 : false),
    refetchIntervalInBackground: true,
  });

  const status = query.data?.status;
  const activeTaskId = query.data?.activeTaskId;
  const previous = useRef<{ organizationId: string; status?: string; activeTaskId?: string } | null>(null);
  useEffect(() => {
    const last = previous.current;
    previous.current = { organizationId, status, activeTaskId };
    if (
      !last?.status ||
      !status ||
      last.organizationId !== organizationId ||
      (last.status === status && last.activeTaskId === activeTaskId)
    )
      return;
    if (status !== "ready" && last.status !== "ready") return;
    void queryClient.invalidateQueries({
      predicate: ({ queryKey }) =>
        queryKey[1] === organizationId &&
        ((queryKey[0] === "factories" &&
          ["llm-models", "line-runner-models", "owner-eligibility", "claude-usage"].includes(String(queryKey[3]))) ||
          (queryKey[0] === "organizations" && queryKey[2] === "selectable-llm-models")),
    });
  }, [organizationId, queryClient, status, activeTaskId]);

  const store = (connection: MeClaudeConnection | undefined) => {
    if (connection) queryClient.setQueryData(queryKey, connection);
  };
  const refresh = () => queryClient.invalidateQueries({ queryKey });
  const startConnection = async (refreshCatalog = false) => {
    const response = await meStartClaudeConnection(
      withOrganizationHeader({
        organizationId,
        body: refreshCatalog ? { refreshCatalog: true } : {},
        signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
      }),
    );
    return response.data?.connection;
  };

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

  const start = useMutation({
    mutationFn: () => startConnection(),
    onSuccess: (connection) => {
      submitCode.reset();
      store(connection);
    },
    onSettled: refresh,
    onError: (error) =>
      showErrorToast(getApiErrorMessage(error, "SuperPlane could not start Claude sign-in. Try again.")),
  });

  const refreshCatalog = useMutation({
    mutationFn: () => startConnection(true),
    onSuccess: store,
    onSettled: refresh,
    onError: (error) =>
      showErrorToast(getApiErrorMessage(error, "SuperPlane could not refresh Claude models. Try again.")),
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
      const response = await meDisconnectClaudeConnection(
        withOrganizationHeader({ organizationId, signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS) }),
      );
      return response.data?.connection;
    },
    onSuccess: store,
    onSettled: refresh,
    onError: () => showErrorToast("SuperPlane could not disconnect Claude. Try again."),
  });

  return { query, start, refreshCatalog, submitCode, cancel, disconnect };
}

export type ClaudeConnection = ReturnType<typeof useClaudeConnection>;
