import { describe, expect, it } from "bun:test";

import type { EventInfo, TriggerEventContext } from "../types";
import { onAlertFiresTriggerRenderer } from "./on_alert";

function buildContext(overrides: Partial<NonNullable<EventInfo>> = {}): TriggerEventContext {
  return {
    event: {
      id: "evt-1",
      createdAt: new Date().toISOString(),
      data: {},
      nodeId: "node-1",
      type: "elastic.onAlertFires",
      ...overrides,
    },
  };
}

describe("onAlertFiresTriggerRenderer.getRootEventValues", () => {
  it("preserves complete payload details and order with the payload timestamp taking precedence", () => {
    const timestamp = new Date(Date.now() - 60_000).toISOString();
    const context = buildContext({
      data: {
        timestamp,
        ruleName: "High CPU",
        alertName: "CPU above threshold",
        ruleId: "rule-1",
        spaceId: "production",
        status: "active",
        severity: "critical",
        tags: ["production", "cpu", "urgent"],
      },
    });

    const details = onAlertFiresTriggerRenderer.getRootEventValues(context);

    expect(details).toEqual({
      "Received At": new Date(timestamp).toLocaleString(),
      Rule: "High CPU",
      "Alert Name": "CPU above threshold",
      Space: "production",
      Status: "active",
      Severity: "critical",
      Tags: "production, cpu, urgent",
    });
    expect(Object.keys(details)).toEqual(["Received At", "Rule", "Alert Name", "Space", "Status", "Severity", "Tags"]);
  });

  it("uses event creation time when the payload is absent", () => {
    const createdAt = new Date().toISOString();
    const context = buildContext({ createdAt, data: undefined });

    expect(onAlertFiresTriggerRenderer.getRootEventValues(context)).toEqual({
      "Received At": new Date(createdAt).toLocaleString(),
    });
  });

  it("returns no details when the event is absent", () => {
    const context: TriggerEventContext = { event: undefined };

    expect(onAlertFiresTriggerRenderer.getRootEventValues(context)).toEqual({});
  });

  it.each([
    {
      name: "rule name wins over alert name and rule ID",
      payload: { ruleName: "High CPU", alertName: "CPU alert", ruleId: "rule-1" },
      expected: { Rule: "High CPU", "Alert Name": "CPU alert" },
    },
    {
      name: "alert name wins over rule ID without a duplicate alert name",
      payload: { alertName: "CPU alert", ruleId: "rule-1" },
      expected: { Rule: "CPU alert" },
    },
    {
      name: "rule ID wins when both names are absent",
      payload: { ruleId: "rule-1" },
      expected: { Rule: "rule-1" },
    },
    {
      name: "equal rule and alert names omit the duplicate alert name",
      payload: { ruleName: "High CPU", alertName: "High CPU", ruleId: "rule-1" },
      expected: { Rule: "High CPU" },
    },
  ])("$name", ({ payload, expected }) => {
    const context = buildContext({ createdAt: "", data: payload });

    expect(onAlertFiresTriggerRenderer.getRootEventValues(context)).toEqual(expected);
  });

  it.each([undefined, ""])("omits empty payload details and uses event creation time for timestamp %j", (timestamp) => {
    const createdAt = new Date().toISOString();
    const context = buildContext({
      createdAt,
      data: { timestamp, ruleName: "", alertName: "", ruleId: "", spaceId: "", status: "", severity: "", tags: [] },
    });

    expect(onAlertFiresTriggerRenderer.getRootEventValues(context)).toEqual({
      "Received At": new Date(createdAt).toLocaleString(),
    });
  });
});
