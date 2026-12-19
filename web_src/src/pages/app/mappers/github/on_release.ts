import { getColorClass, getBackgroundColorClass } from "@/lib/colors";
import type { TriggerEventContext, TriggerRenderer, TriggerRendererContext } from "../types";
import githubIcon from "@/assets/icons/integrations/github.svg";
import type { TriggerProps } from "@/ui/trigger";
import type { BaseNodeMetadata, Release } from "./types";
import { buildGithubSubtitle } from "./utils";

interface OnReleaseConfiguration {
  actions: string[];
}

interface OnReleaseEventData {
  action?: string;
  release?: Release;
}

function releaseAssetSuffix(assetCount: number): string {
  return assetCount === 1 ? "" : "s";
}

/**
 * Renderer for the "github.onRelease" trigger
 */
export const onReleaseTriggerRenderer: TriggerRenderer = {
  getTitleAndSubtitle: (context: TriggerEventContext) => {
    const eventData = context.event?.data as OnReleaseEventData;
    const assetCount = eventData?.release?.assets?.length || 0;
    const releaseName = eventData?.release?.name || eventData?.release?.tag_name || "Release";

    return {
      title: `${releaseName} (${assetCount} asset${releaseAssetSuffix(assetCount)})`,
      subtitle: buildGithubSubtitle(eventData?.action || "", context.event?.createdAt),
    };
  },

  getRootEventValues: (context: TriggerEventContext): Record<string, string> => {
    const eventData = context.event?.data as OnReleaseEventData;
    const { name, tag_name, author, prerelease, html_url } = eventData?.release ?? {};
    const action = eventData?.action;
    const values: Record<string, string> = {
      Name: name || "",
      Tag: tag_name || "",
      Action: action || "",
      Author: author?.login || "",
      Prerelease: prerelease ? "true" : "false",
    };

    if (action !== "deleted") {
      values.URL = html_url || "";
    }

    return values;
  },

  getTriggerProps: (context: TriggerRendererContext) => {
    const { node, definition, lastEvent } = context;
    const metadata = node.metadata as unknown as BaseNodeMetadata;
    const configuration = node.configuration as unknown as OnReleaseConfiguration;
    const metadataItems = [];

    if (metadata?.repository?.name) {
      metadataItems.push({
        icon: "book",
        label: metadata.repository.name,
      });
    }

    if (configuration?.actions) {
      metadataItems.push({
        icon: "funnel",
        label: configuration.actions.join(", "),
      });
    }

    const props: TriggerProps = {
      title: node.name || definition.label || "Unnamed trigger",
      iconSrc: githubIcon,
      iconColor: getColorClass(definition.color),
      collapsedBackground: getBackgroundColorClass(definition.color),
      metadata: metadataItems,
    };

    if (lastEvent) {
      const eventData = lastEvent.data as OnReleaseEventData;
      const assetCount = eventData?.release?.assets?.length || 0;
      const releaseName = eventData?.release?.name || eventData?.release?.tag_name || "Release";

      props.lastEventData = {
        title: `${releaseName} (${assetCount} asset${assetCount !== 1 ? "s" : ""})`,
        subtitle: buildGithubSubtitle(eventData?.action || "", lastEvent.createdAt),
        receivedAt: new Date(lastEvent.createdAt!),
        state: "triggered",
        eventId: lastEvent.id!,
      };
    }

    return props;
  },
};
