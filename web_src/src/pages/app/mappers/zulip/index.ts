import type { ComponentBaseMapper, EventStateRegistry, TriggerRenderer } from "../types";
import { buildActionStateRegistry } from "../eventDisplay";
import { onMessageReceivedTriggerRenderer } from "./on_message_received";
import { sendMessageMapper } from "./send_message";

export const componentMappers: Record<string, ComponentBaseMapper> = {
  sendMessage: sendMessageMapper,
};

export const triggerRenderers: Record<string, TriggerRenderer> = {
  onMessageReceived: onMessageReceivedTriggerRenderer,
};

export const eventStateRegistry: Record<string, EventStateRegistry> = {
  sendMessage: buildActionStateRegistry("sent"),
};
