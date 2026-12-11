import { describe, expect, it, setSystemTime } from "bun:test";
import type { ExecutionInfo } from "../types";
import type { StatuspageIncident } from "./types";
import { getDetailsForIncident, type GetDetailsForIncidentOptions } from "./incident-display";

describe("statuspage getDetailsForIncident", () => {
  const now = Date.now();
  const createdAt = new Date(now - 10 * 60_000).toISOString();
  const updatedAt = new Date(now - 5 * 60_000).toISOString();
  const execution: ExecutionInfo = {
    id: "exec-1",
    createdAt: new Date(now - 60_000).toISOString(),
    updatedAt: new Date(now).toISOString(),
    state: "STATE_FINISHED",
    result: "RESULT_PASSED",
    resultReason: "RESULT_REASON_OK",
    resultMessage: "",
    metadata: {},
    configuration: {},
    rootEvent: undefined,
  };
  const incident: StatuspageIncident = {
    id: "incident-1",
    name: "API outage",
    status: "investigating",
    impact: "major",
    shortlink: "https://status.example.com/incidents/incident-1",
    created_at: createdAt,
    updated_at: updatedAt,
  };
  const incidentFields = [
    ["ID", "incident-1"],
    ["Name", "API outage"],
    ["Status", "investigating"],
    ["Impact", "major"],
    ["Incident URL", "https://status.example.com/incidents/incident-1"],
  ];
  const noUpdates = ["Updates", "No updates recorded"];

  const timestampCases: {
    name: string;
    options?: GetDetailsForIncidentOptions;
    incidentOverrides?: Partial<StatuspageIncident>;
    timestamp?: [label: string, value: string];
    omitsUpdates?: boolean;
  }[] = [
    {
      name: "uses incident creation time and omits populated updates for create",
      options: { componentName: "statuspage.createIncident", execution },
      incidentOverrides: { incident_updates: [{ status: "investigating", body: "Checking API errors" }] },
      timestamp: ["Created At", createdAt],
      omitsUpdates: true,
    },
    {
      name: "uses execution time for get",
      options: { componentName: "statuspage.getIncident", execution },
      timestamp: ["Fetched At", execution.createdAt],
    },
    {
      name: "uses incident update time for update",
      options: { componentName: "statuspage.updateIncident", execution },
      incidentOverrides: { incident_updates: [] },
      timestamp: ["Updated At", updatedAt],
    },
    { name: "uses incident creation time without options", timestamp: ["Created At", createdAt] },
    {
      name: "uses incident creation time before execution time for an empty component name",
      options: { componentName: "", execution },
      timestamp: ["Created At", createdAt],
    },
    {
      name: "uses execution start time when the update timestamp is missing",
      options: { componentName: "statuspage.updateIncident", execution },
      incidentOverrides: { updated_at: undefined },
      timestamp: ["Started At", execution.createdAt],
    },
    {
      name: "uses execution start time when the creation timestamp is empty",
      options: { componentName: "statuspage.createIncident", execution },
      incidentOverrides: { created_at: "" },
      timestamp: ["Started At", execution.createdAt],
      omitsUpdates: true,
    },
    {
      name: "uses execution start time for an unknown component",
      options: { componentName: "statuspage.unknown", execution },
      timestamp: ["Started At", execution.createdAt],
    },
    {
      name: "omits the timestamp for get when execution time is unavailable",
      options: { componentName: "statuspage.getIncident" },
    },
  ];

  it.each(timestampCases)("$name", ({ options, incidentOverrides, timestamp, omitsUpdates }) => {
    const details = getDetailsForIncident({ ...incident, ...incidentOverrides }, options);
    expect(Object.entries(details)).toEqual([
      ...(timestamp ? [[timestamp[0], new Date(timestamp[1]).toLocaleString()]] : []),
      ...incidentFields,
      ...(omitsUpdates ? [] : [noUpdates]),
    ]);
  });

  it("shows ordered dash fields without a timestamp when the incident and execution are unavailable", () => {
    const missingIncident = undefined as unknown as StatuspageIncident;

    expect(Object.entries(getDetailsForIncident(missingIncident))).toEqual([
      ["ID", "-"],
      ["Name", "-"],
      ["Status", "-"],
      ["Impact", "-"],
      ["Incident URL", "-"],
      noUpdates,
    ]);
  });

  it("keeps update order and formats relative timestamps, comments, and missing values", () => {
    setSystemTime(new Date(now));
    try {
      const details = getDetailsForIncident({
        ...incident,
        incident_updates: [{ status: "identified", created_at: updatedAt, body: "  Found the cause  " }, { body: " " }],
      });

      expect(Object.entries(details)).toEqual([
        ["Created At", new Date(createdAt).toLocaleString()],
        ...incidentFields,
        ["Updates", "identified (5m ago): Found the cause | - (-): -"],
      ]);
    } finally {
      setSystemTime();
    }
  });
});
