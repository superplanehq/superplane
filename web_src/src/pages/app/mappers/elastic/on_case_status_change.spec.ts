import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import elasticIcon from "@/assets/icons/integrations/elastic.svg";
import type { TriggerRendererContext } from "../types";
import { onCaseStatusChangeTriggerRenderer } from "./on_case_status_change";

const context: TriggerRendererContext = {
  node: {
    id: "case-trigger",
    name: "",
    componentName: "elastic.onCaseStatusChange",
    isCollapsed: false,
  },
  definition: {
    name: "elastic.onCaseStatusChange",
    label: "On Case Status Change",
    description: "",
    icon: "",
    color: "yellow",
  },
  lastEvent: undefined,
};

describe("onCaseStatusChangeTriggerRenderer.getTriggerProps", () => {
  it.each([
    { configuration: undefined, label: "On Case Status Change", title: "On Case Status Change" },
    { configuration: {}, label: "On Case Status Change", title: "On Case Status Change" },
    {
      configuration: { cases: [], statuses: [], severities: [], tags: [] },
      label: "",
      title: "Unnamed trigger",
    },
  ])(
    "returns empty metadata without a last event for configuration $configuration",
    ({ configuration, label, title }) => {
      const fixture: TriggerRendererContext = {
        ...context,
        node: { ...context.node, configuration },
        definition: { ...context.definition, label },
      };

      const props = onCaseStatusChangeTriggerRenderer.getTriggerProps(fixture);

      expect(props).toEqual({
        title,
        iconSrc: elasticIcon,
        collapsedBackground: "bg-yellow-100",
        metadata: [],
      });
      expect(props.lastEventData).toBeUndefined();
    },
  );

  it("preserves ordered metadata, case ID fallback, tag filtering, and last event output", () => {
    const receivedAt = new Date(new Date().getTime() - 5 * 60 * 1000);
    const fixture: TriggerRendererContext = {
      ...context,
      node: {
        ...context.node,
        name: "Case updates",
        configuration: {
          cases: ["known-case", "unknown-case"],
          statuses: ["open", "closed"],
          severities: ["high", "low"],
          tags: [{ value: "security" }, { value: "" }, {}, { value: "production" }],
        },
        metadata: { caseNames: { "known-case": "Database incident" } },
      },
      lastEvent: {
        id: "event-1",
        nodeId: context.node.id,
        type: "elastic.caseStatusChange",
        createdAt: receivedAt.toISOString(),
        data: { id: "known-case", title: "Database incident", status: "closed", severity: "high" },
      },
    };

    const props = onCaseStatusChangeTriggerRenderer.getTriggerProps(fixture);

    expect(props).toMatchObject({
      title: "Case updates",
      iconSrc: elasticIcon,
      collapsedBackground: "bg-yellow-100",
      lastEventData: {
        title: 'Case "Database incident" changed to closed',
        receivedAt,
        state: "triggered",
        eventId: "event-1",
      },
    });
    expect(props.metadata).toEqual([
      { icon: "folder", label: "Database incident, unknown-case" },
      { icon: "activity", label: "open, closed" },
      { icon: "alert-triangle", label: "high, low" },
      { icon: "tag", label: "security, production" },
    ]);
    expect(renderToStaticMarkup(props.lastEventData?.subtitle)).toContain("5m ago");
  });

  it("keeps an empty tag item when a nonempty tags list has no values", () => {
    const fixture: TriggerRendererContext = {
      ...context,
      node: { ...context.node, configuration: { tags: [{ value: "" }, {}] } },
    };

    expect(onCaseStatusChangeTriggerRenderer.getTriggerProps(fixture).metadata).toEqual([{ icon: "tag", label: "" }]);
  });
});
