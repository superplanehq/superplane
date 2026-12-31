import { useQueryClient, type QueryFilters } from "@tanstack/react-query";
import { useCallback, useLayoutEffect, useRef } from "react";

import { usePermissions } from "@/contexts/usePermissions";
import { useWebSocket } from "@/lib/reactUseWebsocket";

import { integrationKeys } from "./useIntegrations";

export function WebhookSetupListener({
  organizationId,
  organizationSlug,
}: {
  organizationId: string;
  organizationSlug: string;
}) {
  const { canAct } = usePermissions();
  const queryClient = useQueryClient();
  const enabled = Boolean(organizationId) && (canAct("integrations", "read") || canAct("factories", "read"));
  const refreshRef = useRef<(() => void) | null>(null);

  useLayoutEffect(() => {
    if (!enabled) return;

    const pendingFollowUps = new Set<Promise<unknown>>();
    const refreshQueries = (filters: QueryFilters) => {
      // An older response can clear invalidation even though it predates the update.
      const fetchingQueries = queryClient
        .getQueryCache()
        .findAll({ ...filters, type: "active", fetchStatus: "fetching" });
      for (const query of fetchingQueries) {
        const request = query.promise;
        if (!request || query.isStatic() || pendingFollowUps.has(request)) continue;

        pendingFollowUps.add(request);
        const refreshAfterRequest = () => {
          if (!pendingFollowUps.delete(request)) return;
          void queryClient.invalidateQueries(
            { predicate: (candidate) => candidate === query },
            { cancelRefetch: false },
          );
        };
        void request.then(refreshAfterRequest, refreshAfterRequest);
      }

      void queryClient.invalidateQueries(filters, { cancelRefetch: false });
    };

    refreshRef.current = () => {
      // The workspace board uses the route slug, while other views can use the UUID.
      for (const organizationKey of new Set([organizationId, organizationSlug])) {
        if (!organizationKey) continue;

        refreshQueries({
          queryKey: integrationKeys.connected(organizationKey),
          predicate: ({ queryKey }) =>
            queryKey[3] === "workspace" || queryKey.length <= integrationKeys.integration(organizationKey, "").length,
        });
        refreshQueries({
          queryKey: ["factories", organizationKey],
          predicate: ({ queryKey }) => queryKey.length === 4 && queryKey[3] === "intakes",
        });
      }
    };

    return () => {
      refreshRef.current = null;
      pendingFollowUps.clear();
    };
  }, [enabled, organizationId, organizationSlug, queryClient]);

  const refresh = useCallback(() => refreshRef.current?.(), []);
  const onMessage = useCallback(
    (message: MessageEvent<string>) => {
      try {
        if (JSON.parse(message.data)?.event === "webhook_setup_changed") refresh();
      } catch {
        // Ignore unrecognized messages on the live update connection.
      }
    },
    [refresh],
  );

  const protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
  const url = `${protocol}//${window.location.host}/ws/integrations/webhook-setup?organization_id=${encodeURIComponent(organizationId)}`;
  useWebSocket(
    enabled ? url : null,
    {
      onOpen: refresh,
      onMessage,
      shouldReconnect: () => true,
      reconnectAttempts: Number.POSITIVE_INFINITY,
      reconnectInterval: 3000,
      heartbeat: false,
    },
    enabled,
  );
  return null;
}
