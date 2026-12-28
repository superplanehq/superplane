import { describe, expect, it } from "bun:test";
import type { ComponentBaseContext } from "../types";
import { updateIncidentMapper } from "./update_incident";

function buildComponentContext(configuration: Record<string, unknown> | undefined): ComponentBaseContext {
  const node = {
    id: "node-1",
    name: "Update Incident",
    componentName: "rootly.updateIncident",
    isCollapsed: false,
    configuration,
    metadata: {},
  };
  return {
    nodes: [node],
    node,
    componentDefinition: {
      name: "rootly.updateIncident",
      label: "Update Incident",
      description: "",
      icon: "rootly",
      color: "blue",
    },
    lastExecutions: [],
    currentUser: undefined,
    actions: { invokeNodeExecutionHook: async () => {} },
  };
}

describe("updateIncidentMapper.props", () => {
  const scalarConfiguration = {
    incidentId: "incident-1",
    status: "resolved",
    subStatus: "closed",
    severity: "critical",
    title: "API outage",
    summary: "Requests fail",
  };

  const cases: {
    name: string;
    configuration: Record<string, unknown> | undefined;
    labels: string[];
  }[] = [
    {
      name: "preserves incident, scalar, and collection label order and counts",
      configuration: {
        ...scalarConfiguration,
        services: ["service-1"],
        teams: ["team-1", "team-2"],
        labels: ["label-1", "label-2", "label-3"],
      },
      labels: [
        "Incident: incident-1",
        "Updating: Status: resolved, Sub-Status, Severity, Title, Summary, Services (1), Teams (2), Labels (3)",
      ],
    },
    {
      name: "omits empty collections while preserving incident and scalar labels",
      configuration: { ...scalarConfiguration, services: [], teams: [], labels: [] },
      labels: ["Incident: incident-1", "Updating: Status: resolved, Sub-Status, Severity, Title, Summary"],
    },
    {
      name: "omits the update item when all collections are empty",
      configuration: { incidentId: "incident-1", services: [], teams: [], labels: [] },
      labels: ["Incident: incident-1"],
    },
    { name: "returns empty metadata for missing configuration", configuration: undefined, labels: [] },
    { name: "returns empty metadata for empty configuration", configuration: {}, labels: [] },
    {
      name: "ignores strings in each collection field",
      configuration: { services: "service-1", teams: "team-1", labels: "label-1" },
      labels: [],
    },
    {
      name: "ignores objects with positive lengths in each collection field",
      configuration: { services: { length: 1 }, teams: { length: 2 }, labels: { length: 3 } },
      labels: [],
    },
    {
      name: "preserves valid collection labels alongside malformed collections",
      configuration: { incidentId: "incident-1", services: "service-1", teams: ["team-1"], labels: { length: 3 } },
      labels: ["Incident: incident-1", "Updating: Teams (1)"],
    },
  ];

  it.each(cases)("$name", ({ configuration, labels }) => {
    const props = updateIncidentMapper.props(buildComponentContext(configuration));

    expect(props.metadata?.map((item) => item.label)).toEqual(labels);
  });
});
