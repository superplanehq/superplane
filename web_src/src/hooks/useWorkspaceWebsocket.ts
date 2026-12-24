import { useWebSocket } from "@/lib/reactUseWebsocket";
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useRef } from "react";
import { factoryQueryKeys } from "./useFactoryData";

const SOCKET_SERVER_URL = `${window.location.protocol === "https:" ? "wss:" : "ws:"}//${window.location.host}/ws/factories/`;

type FactoryWorkOrderUpdatedPayload = {
  factoryId?: string;
  orderId?: string;
  reason?: string;
};

export type FactoryWebsocketMessage = {
  event?: string;
  payload?: FactoryWorkOrderUpdatedPayload;
};

function parseFactoryEvent(event: MessageEvent<unknown>): FactoryWebsocketMessage | null {
  try {
    return JSON.parse(event.data as string) as FactoryWebsocketMessage;
  } catch (error) {
    console.warn("factory ws: failed to parse message", error);
    return null;
  }
}

type WorkspaceWebsocketOptions = {
  enabled?: boolean;
  stream?: "all" | "configuration";
  onEvent?: (message: FactoryWebsocketMessage) => void;
  onReconnect?: () => void;
};

export function useWorkspaceWebsocket(
  organizationId: string,
  factoryId: string,
  { enabled = true, stream = "configuration", onEvent, onReconnect }: WorkspaceWebsocketOptions = {},
): void {
  const queryClient = useQueryClient();
  const connectedUrl = useRef<string | null>(null);
  const url =
    organizationId && factoryId
      ? `${SOCKET_SERVER_URL}${factoryId}?organization_id=${organizationId}${stream === "configuration" ? "&stream=configuration" : ""}`
      : null;

  const refreshConfigurationSource = useCallback(async () => {
    const query = { queryKey: factoryQueryKeys.configurationSource(organizationId, factoryId), exact: true };
    // Restart even the initial request if a commit arrives before it completes.
    await queryClient.cancelQueries(query);
    await queryClient.invalidateQueries(query);
  }, [queryClient, organizationId, factoryId]);

  const onMessage = useCallback(
    (event: MessageEvent<unknown>) => {
      const message = parseFactoryEvent(event);
      if (!url || !message || (message.payload?.factoryId && message.payload.factoryId !== factoryId)) return;

      if (message.event === "work_order_updated" && message.payload?.reason === "configuration_source") {
        void refreshConfigurationSource();
        return;
      }
      onEvent?.(message);
    },
    [factoryId, onEvent, refreshConfigurationSource, url],
  );

  const onOpen = useCallback(() => {
    if (!url) return;

    // Catch commits between the initial read and the socket opening, or while disconnected.
    void refreshConfigurationSource();
    if (connectedUrl.current === url) onReconnect?.();
    connectedUrl.current = url;
  }, [onReconnect, refreshConfigurationSource, url]);

  useWebSocket(
    url,
    {
      shouldReconnect: () => true,
      reconnectAttempts: Number.POSITIVE_INFINITY,
      reconnectInterval: 3000,
      heartbeat: false,
      share: false,
      onMessage,
      onOpen,
    },
    enabled && url !== null,
  );
}
