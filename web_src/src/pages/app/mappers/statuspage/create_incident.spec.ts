import { describe, expect, it } from "bun:test";
import { createIncidentMapper } from "./create_incident";
import type { ComponentBaseContext, NodeInfo } from "../types";
import type { StatuspageNodeMetadata } from "./types";

function makeContext(overrides: Partial<NodeInfo> = {}): ComponentBaseContext {
  return {
    nodes: [],
    node: {
      id: "n1",
      name: "Create Incident",
      componentName: "statuspage.createIncident",
      isCollapsed: false,
      ...overrides,
    },
    componentDefinition: {
      name: "statuspage.createIncident",
      label: "Create Incident",
      description: "",
      icon: "zap",
      color: "blue",
    },
    lastExecutions: [],
    currentUser: undefined,
    actions: { invokeNodeExecutionHook: async () => {} },
  };
}

describe("statuspage createIncidentMapper.props", () => {
  const cases: Array<{
    name: string;
    configuration?: NodeInfo["configuration"];
    metadata?: StatuspageNodeMetadata;
    expectedLabel?: string;
  }> = [
    { name: "absent configuration" },
    { name: "metadata without configuration", metadata: { componentNames: ["API"] } },
    { name: "absent components", configuration: {}, metadata: { componentNames: ["API"] } },
    { name: "empty components", configuration: { components: [] }, metadata: { componentNames: ["API"] } },
    {
      name: "absent metadata names",
      configuration: { components: [{ componentId: "api" }] },
      expectedLabel: "1 component(s)",
    },
    {
      name: "empty metadata names",
      configuration: { components: [{ componentId: "api" }, { componentId: "web" }] },
      metadata: { componentNames: [] },
      expectedLabel: "2 component(s)",
    },
    {
      name: "metadata names take precedence and preserve order",
      configuration: { components: [{ componentId: "api" }] },
      metadata: { componentNames: ["Web", "API"] },
      expectedLabel: "Web, API",
    },
    {
      name: "a nonempty array of empty names retains the badge",
      configuration: { components: [{ componentId: "api" }] },
      metadata: { componentNames: [""] },
      expectedLabel: "",
    },
    {
      name: "a joined label of exactly 60 characters",
      configuration: { components: [{ componentId: "api" }] },
      metadata: { componentNames: ["123456789012345678901234567890", "1234567890123456789012345678"] },
      expectedLabel: "123456789012345678901234567890, 1234567890123456789012345678",
    },
    {
      name: "a joined label longer than 60 characters",
      configuration: { components: [{ componentId: "api" }] },
      metadata: { componentNames: ["123456789012345678901234567890", "123456789012345678901234567890"] },
      expectedLabel: "123456789012345678901234567890, 1234567890123456789012345678...",
    },
  ];

  it.each(cases)("handles $name", ({ configuration, metadata, expectedLabel }) => {
    const props = createIncidentMapper.props!(makeContext({ configuration, metadata }));
    const componentValues = props.specs?.[0].values?.filter((value) => value.badges?.[0].label === "Components:");

    expect(componentValues?.map((value) => value.badges?.[1].label)).toEqual(
      expectedLabel === undefined ? [] : [expectedLabel],
    );
  });

  it("preserves all incident options, their order, and component badge styles", () => {
    const props = createIncidentMapper.props!(
      makeContext({
        configuration: {
          incidentType: "scheduled",
          statusRealtime: "investigating",
          statusScheduled: "scheduled",
          body: "Maintenance details",
          impactOverride: "minor",
          scheduledFor: "start",
          scheduledUntil: "end",
          components: [{ componentId: "api", status: "degraded_performance" }],
        },
        metadata: { componentNames: ["API"] },
      }),
    );
    const values = props.specs?.[0].values;

    expect(values?.map((value) => value.badges?.map((badge) => badge.label))).toEqual([
      ["Type:", "Scheduled"],
      ["Status:", "investigating"],
      ["Body:", "Maintenance details"],
      ["Impact:", "minor"],
      ["Scheduled:", "start – end"],
      ["Components:", "API"],
    ]);
    expect(values?.[5]).toEqual({
      badges: [
        { label: "Components:", bgColor: "bg-gray-100", textColor: "text-gray-700" },
        { label: "API", bgColor: "bg-gray-100", textColor: "text-gray-800" },
      ],
    });
  });
});
