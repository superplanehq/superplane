import { getColorClass, getBackgroundColorClass } from "@/lib/colors";
import type { TriggerEventContext, TriggerRenderer, TriggerRendererContext } from "../types";
import githubIcon from "@/assets/icons/integrations/github.svg";
import type { TriggerProps } from "@/ui/trigger";
import type { BaseNodeMetadata, PullRequest } from "./types";
import { buildGithubSubtitle } from "./utils";

interface OnPRReviewConfiguration {
  contentFilter?: string;
}

interface OnPRReviewEventData {
  action?: string;
  pull_request?: PullRequest;
  review?: {
    body?: string;
    html_url?: string;
    user?: {
      login?: string;
    };
  };
  review_comments?: Array<{
    body?: string;
    path?: string;
  }>;
}

function buildOnPRReviewMetadataItems(metadata?: BaseNodeMetadata, configuration?: OnPRReviewConfiguration) {
  const metadataItems = [];

  if (metadata?.repository?.name) {
    metadataItems.push({
      icon: "book",
      label: metadata.repository.name,
    });
  }

  if (configuration?.contentFilter) {
    metadataItems.push({
      icon: "funnel",
      label: `Filter: ${configuration.contentFilter}`,
    });
  }

  return metadataItems;
}

export const onPRReviewTriggerRenderer: TriggerRenderer = {
  getTitleAndSubtitle: (context: TriggerEventContext) => {
    const eventData = context.event?.data as OnPRReviewEventData;
    const prNumber = eventData?.pull_request?.number || "";

    return {
      title: `#${prNumber} - PR Review`,
      subtitle: buildGithubSubtitle(`By ${eventData?.review?.user?.login || "unknown"}`, context.event?.createdAt),
    };
  },

  getRootEventValues: (context: TriggerEventContext): Record<string, string> => {
    const { createdAt, data } = context.event ?? {};
    const { review, review_comments, pull_request } = (data as OnPRReviewEventData | undefined) ?? {};

    return {
      "Received At": createdAt ? new Date(createdAt).toLocaleString() : "-",
      Author: review?.user?.login || "-",
      "Review Body": review?.body || "-",
      "Review URL": review?.html_url || "-",
      "Inline Comments": review_comments?.length?.toString() || "0",
      ...prFields(pull_request),
    };
  },

  getTriggerProps: (context: TriggerRendererContext) => {
    const { node, definition, lastEvent } = context;
    const metadata = node.metadata as unknown as BaseNodeMetadata;
    const configuration = node.configuration as unknown as OnPRReviewConfiguration;

    const props: TriggerProps = {
      title: node.name || definition.label || "Unnamed trigger",
      iconSrc: githubIcon,
      iconColor: getColorClass(definition.color),
      collapsedBackground: getBackgroundColorClass(definition.color),
      metadata: buildOnPRReviewMetadataItems(metadata, configuration),
    };

    if (lastEvent) {
      const eventData = lastEvent.data as OnPRReviewEventData;
      const prNumber = eventData?.pull_request?.number || "";

      props.lastEventData = {
        title: `#${prNumber} - PR Review`,
        subtitle: buildGithubSubtitle(`By ${eventData?.review?.user?.login || "unknown"}`, lastEvent.createdAt),
        receivedAt: new Date(lastEvent.createdAt),
        state: "triggered",
        eventId: lastEvent.id,
      };
    }

    return props;
  },
};

function prFields(pullRequest: PullRequest | undefined): Record<string, string> {
  const { number, title, html_url, _links, url, head } = pullRequest ?? {};

  return {
    "PR Number": number?.toString() || "-",
    "PR Title": title || "-",
    "PR URL": html_url || _links?.html?.href || url || "-",
    "Branch Name": head?.ref || "-",
    "Head SHA": head?.sha || "-",
  };
}
