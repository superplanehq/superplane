import { getBackgroundColorClass, getColorClass } from "@/lib/colors";
import type React from "react";
import type { EventInfo, TriggerEventContext, TriggerRenderer, TriggerRendererContext } from "../types";
import { renderTimeAgo, renderWithTimeAgo } from "@/components/TimeAgo";
import type { TriggerProps } from "@/ui/trigger";
import zulipIcon from "@/assets/icons/integrations/zulip.svg";

interface MessageReceivedEventData {
  id?: number | string;
  senderEmail?: string;
  senderFullName?: string;
  stream?: string;
  topic?: string;
  text?: string;
  timestamp?: number;
  trigger?: string;
}

/**
 * Renderer for the "zulip.onMessageReceived" trigger
 */
export const onMessageReceivedTriggerRenderer: TriggerRenderer = {
  getTitleAndSubtitle: (context: TriggerEventContext): { title: string; subtitle: string | React.ReactNode } => {
    const eventData = context.event?.data as MessageReceivedEventData | undefined;
    const title = eventData?.text?.trim() ? eventData.text : "Zulip message";
    const subtitle = buildSubtitle(eventData?.senderFullName || eventData?.senderEmail || "", context.event?.createdAt);

    return {
      title,
      subtitle,
    };
  },

  getRootEventValues: (context: TriggerEventContext): Record<string, string> => {
    const eventData = context.event?.data as MessageReceivedEventData | undefined;

    return {
      Sender: stringOrDash(eventData?.senderFullName || eventData?.senderEmail),
      Stream: stringOrDash(eventData?.stream),
      Topic: stringOrDash(eventData?.topic),
      Text: stringOrDash(eventData?.text),
      Timestamp: stringOrDash(eventData?.timestamp),
    };
  },

  getTriggerProps: (context: TriggerRendererContext) => {
    const { node, definition, lastEvent } = context;
    const props: TriggerProps = {
      title: node.name || definition.label || "Unnamed trigger",
      iconSrc: zulipIcon,
      iconSlug: "zulip",
      iconColor: getColorClass(definition.color),
      collapsedBackground: getBackgroundColorClass(definition.color),
      metadata: [],
    };

    if (lastEvent) {
      props.lastEventData = lastMessageEventData(lastEvent);
    }

    return props;
  },
};

function lastMessageEventData(lastEvent: NonNullable<EventInfo>): NonNullable<TriggerProps["lastEventData"]> {
  const eventData = lastEvent.data as MessageReceivedEventData | undefined;
  const title = eventData?.text?.trim() ? eventData.text : "Zulip message";
  const subtitle = buildSubtitle(eventData?.senderFullName || eventData?.senderEmail || "", lastEvent.createdAt);

  return {
    title,
    subtitle,
    receivedAt: new Date(lastEvent.createdAt),
    state: "triggered",
    eventId: lastEvent.id,
  };
}

function stringOrDash(value?: unknown): string {
  if (value === undefined || value === null || value === "") {
    return "-";
  }

  return String(value);
}

function buildSubtitle(content: string, createdAt?: string): string | React.ReactNode {
  if (content && createdAt) {
    return renderWithTimeAgo(content, new Date(createdAt));
  }
  return content || (createdAt ? renderTimeAgo(new Date(createdAt)) : "");
}
