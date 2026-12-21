import { describe, expect, it } from "bun:test";

import type { EventInfo, TriggerEventContext, TriggerRendererContext } from "../types";
import { onReleaseTriggerRenderer } from "./on_release";
import { buildSubtitle as buildGithubSubtitle } from "../eventDisplay";

describe("onReleaseTriggerRenderer", () => {
  const titleCases: { name: string; data: unknown; title: string }[] = [
    { name: "missing event data", data: undefined, title: "Release (0 assets)" },
    { name: "missing release", data: {}, title: "Release (0 assets)" },
    { name: "missing name and tag", data: { release: {} }, title: "Release (0 assets)" },
    { name: "empty name and tag", data: { release: { name: "", tag_name: "" } }, title: "Release (0 assets)" },
    { name: "missing name with a tag", data: { release: { tag_name: "v1.0" } }, title: "v1.0 (0 assets)" },
    {
      name: "empty name with a tag and no assets",
      data: { release: { name: "", tag_name: "v1.0", assets: [] } },
      title: "v1.0 (0 assets)",
    },
    {
      name: "name before tag with one asset",
      data: { release: { name: "First release", tag_name: "v1.0", assets: [{}] } },
      title: "First release (1 asset)",
    },
    {
      name: "two assets",
      data: { release: { name: "First release", assets: [{}, {}] } },
      title: "First release (2 assets)",
    },
  ];

  it.each(titleCases)("formats $name through both display paths", ({ data, title }) => {
    const event = releaseEvent(data);
    const eventContext: TriggerEventContext = { event };

    expect(onReleaseTriggerRenderer.getTitleAndSubtitle(eventContext).title).toBe(title);
    expect(onReleaseTriggerRenderer.getTriggerProps(triggerContext(event)).lastEventData?.title).toBe(title);
  });

  it("handles an absent event without adding last-event data", () => {
    expect(onReleaseTriggerRenderer.getTitleAndSubtitle({ event: undefined }).title).toBe("Release (0 assets)");
    expect(onReleaseTriggerRenderer.getTriggerProps(triggerContext(undefined)).lastEventData).toBeUndefined();
  });

  it("preserves metadata, subtitles, and last-event fields", () => {
    const event = releaseEvent({ action: "published", release: { name: "First release" } });
    const props = onReleaseTriggerRenderer.getTriggerProps(triggerContext(event));
    const subtitle = buildGithubSubtitle("published", event.createdAt);

    expect(props.title).toBe("Release trigger");
    expect(props.metadata).toEqual([
      { icon: "book", label: "acme/snaketoy" },
      { icon: "funnel", label: "published, edited" },
    ]);
    expect(onReleaseTriggerRenderer.getTitleAndSubtitle({ event }).subtitle).toEqual(subtitle);
    expect(props.lastEventData).toEqual({
      title: "First release (0 assets)",
      subtitle,
      receivedAt: new Date(event.createdAt),
      state: "triggered",
      eventId: event.id,
    });
  });
});

function releaseEvent(data: unknown): NonNullable<EventInfo> {
  return {
    id: "evt-1",
    createdAt: new Date().toISOString(),
    nodeId: "node-1",
    type: "github.release",
    data,
  };
}

function triggerContext(lastEvent: EventInfo): TriggerRendererContext {
  return {
    node: {
      id: "node-1",
      name: "Release trigger",
      componentName: "github.onRelease",
      isCollapsed: false,
      metadata: { repository: { name: "acme/snaketoy" } },
      configuration: { actions: ["published", "edited"] },
    },
    definition: {
      name: "github.onRelease",
      label: "On Release",
      description: "",
      icon: "github",
      color: "gray",
    },
    lastEvent,
  };
}
