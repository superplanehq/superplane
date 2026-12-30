import { getBackgroundColorClass } from "@/lib/colors";
import React from "react";
import type {
  CustomFieldRenderer,
  NodeInfo,
  TriggerEventContext,
  TriggerRenderer,
  TriggerRendererContext,
} from "../types";
import type { TriggerProps } from "@/ui/trigger";
import dockerIcon from "@/assets/icons/integrations/docker.svg";
import type { Repository, RepositoryMetadata } from "./types";
import { renderTimeAgo } from "@/components/TimeAgo";
import { formatTimestampInUserTimezone } from "@/lib/timezone";
import type { Predicate } from "../eventDisplay";
import { formatPredicate, stringOrDash } from "../eventDisplay";
import type { MetadataItem } from "@/ui/metadataList";
import { DockerHubWebhookSetup } from "./webhookSetup";

export interface OnImagePushMetadata {
  repository?: RepositoryMetadata;
  webhookUrl?: string;
}

export interface OnImagePushConfiguration {
  repository?: string;
  tags?: Predicate[];
}

interface PushData {
  tag?: string;
  pushed_at?: number;
  pusher?: string;
}

interface ImagePushEvent {
  push_data?: PushData;
  repository?: Repository;
}

function imagePushTitle(eventData?: ImagePushEvent): string {
  const repository = eventData?.repository?.repo_name;
  if (!repository) {
    return "Image push";
  }
  const tag = eventData?.push_data?.tag;
  return tag ? `${repository}:${tag}` : repository;
}

function createdAtSubtitle(createdAt?: string) {
  return createdAt ? renderTimeAgo(new Date(createdAt)) : "";
}

function repositoryVisibility(isPrivate?: boolean): string {
  if (isPrivate === undefined) {
    return "-";
  }
  return isPrivate ? "Private" : "Public";
}

function pushedAtLabel(pushedAt?: number): string {
  if (!pushedAt) {
    return "-";
  }
  return formatTimestampInUserTimezone(new Date(pushedAt * 1000).toISOString());
}

function imagePushRootEventValues(eventData?: ImagePushEvent): Record<string, string> {
  const repository = eventData?.repository;
  const pushData = eventData?.push_data;
  return {
    Repository: stringOrDash(repository?.repo_name),
    Tag: stringOrDash(pushData?.tag),
    Pusher: stringOrDash(pushData?.pusher),
    "Pushed At": pushedAtLabel(pushData?.pushed_at),
    "Repository URL": stringOrDash(repository?.repo_url),
    Visibility: repositoryVisibility(repository?.is_private),
    Stars: stringOrDash(repository?.star_count),
    Pulls: stringOrDash(repository?.pull_count),
  };
}

/**
 * Renderer for the "dockerhub.onImagePush" trigger
 */
export const onImagePushTriggerRenderer: TriggerRenderer = {
  getTitleAndSubtitle: (context: TriggerEventContext): { title: string; subtitle: string | React.ReactNode } => {
    const eventData = context.event?.data as ImagePushEvent;
    return {
      title: imagePushTitle(eventData),
      subtitle: createdAtSubtitle(context.event?.createdAt),
    };
  },

  getRootEventValues: (context: TriggerEventContext): Record<string, string> => {
    return imagePushRootEventValues(context.event?.data as ImagePushEvent);
  },

  getTriggerProps: (context: TriggerRendererContext) => {
    const { node, definition, lastEvent } = context;
    const metadata = node.metadata as OnImagePushMetadata | undefined;
    const configuration = node.configuration as OnImagePushConfiguration | undefined;
    const metadataItems: MetadataItem[] = [];

    if (metadata?.repository) {
      metadataItems.push({
        icon: "package",
        label: getRepositoryLabel(metadata),
      });
    }

    if (configuration?.tags?.length) {
      metadataItems.push({
        icon: "tag",
        label: configuration.tags.map(formatPredicate).join(", "),
      });
    }

    const props: TriggerProps = {
      title: node.name || definition.label || "Unnamed trigger",
      iconSrc: dockerIcon,
      collapsedBackground: getBackgroundColorClass(definition.color),
      metadata: metadataItems,
    };

    if (lastEvent) {
      const { title, subtitle } = onImagePushTriggerRenderer.getTitleAndSubtitle({ event: lastEvent });
      props.lastEventData = {
        title,
        subtitle,
        receivedAt: new Date(lastEvent.createdAt),
        state: "triggered",
        eventId: lastEvent.id,
      };
    }

    return props;
  },
};

export const onImagePushCustomFieldRenderer: CustomFieldRenderer = {
  render: (node: NodeInfo) => {
    const metadata = node.metadata as OnImagePushMetadata | undefined;
    return (
      <DockerHubWebhookSetup
        nodeId={node.id}
        repository={getRepositoryLabel(metadata)}
        hasWebhook={Boolean(metadata?.webhookUrl)}
      />
    );
  },
};

function getRepositoryLabel(metadata?: OnImagePushMetadata): string | undefined {
  return metadata?.repository?.namespace
    ? `${metadata.repository.namespace}/${metadata.repository.name}`
    : metadata?.repository?.name;
}
