import { render } from "@testing-library/react";
import { describe, expect, it } from "bun:test";
import type { TriggerRendererContext } from "../types";
import { onEventTriggerRenderer } from "./on_incident_timeline_event";

const triggerName = "rootly.onIncidentTimelineEvent";

function timelineContext(
  configuration?: TriggerRendererContext["node"]["configuration"],
  lastEvent?: TriggerRendererContext["lastEvent"],
): TriggerRendererContext {
  return {
    node: { id: "node-1", name: "Incident timeline", componentName: triggerName, isCollapsed: false, configuration },
    definition: {
      name: triggerName,
      label: "On Incident Timeline Event",
      description: "",
      icon: "rootly",
      color: "gray",
    },
    lastEvent,
  };
}

describe("onEventTriggerRenderer.getTriggerProps", () => {
  it.each([
    { name: "missing configuration", configuration: undefined },
    { name: "omitted fields", configuration: {} },
    {
      name: "empty filters and visibility",
      configuration: { incidentStatus: [], severity: [], service: [], team: [], eventSource: [], visibility: "" },
    },
  ])("omits metadata for $name", ({ configuration }) => {
    const props = onEventTriggerRenderer.getTriggerProps(timelineContext(configuration));

    expect(props.metadata).toEqual([]);
  });

  it("shows only populated filters when some fields are absent or empty", () => {
    const props = onEventTriggerRenderer.getTriggerProps(
      timelineContext({ team: ["Platform"], incidentStatus: [], service: ["API"], visibility: "" }),
    );

    expect(props.metadata).toEqual([
      { icon: "layers", label: "Service: API" },
      { icon: "users", label: "Team: Platform" },
    ]);
  });

  it("shows visibility on its own when no filters are set", () => {
    const props = onEventTriggerRenderer.getTriggerProps(timelineContext({ visibility: "internal" }));

    expect(props.metadata).toEqual([{ icon: "eye", label: "Visibility: internal" }]);
  });

  it("keeps filter metadata in display order alongside the last event", () => {
    const createdAt = new Date(Date.now() - 330_000);
    const props = onEventTriggerRenderer.getTriggerProps(
      timelineContext(
        {
          visibility: "internal",
          eventSource: ["web", "api"],
          team: ["Platform", "Payments"],
          service: ["Checkout", "API"],
          severity: ["SEV2", "SEV1"],
          incidentStatus: ["resolved", "started"],
        },
        {
          id: "event-1",
          createdAt: createdAt.toISOString(),
          nodeId: "node-1",
          type: triggerName,
          data: {
            event: "Incident resolved",
            kind: "status_changed",
            incident: { title: "Checkout outage", severity: "SEV2", status: "resolved" },
          },
        },
      ),
    );

    expect(props.metadata).toEqual([
      { icon: "funnel", label: "Status: resolved, started" },
      { icon: "alert-circle", label: "Severity: SEV2, SEV1" },
      { icon: "layers", label: "Service: Checkout, API" },
      { icon: "users", label: "Team: Platform, Payments" },
      { icon: "activity", label: "Source: web, api" },
      { icon: "eye", label: "Visibility: internal" },
    ]);
    expect(props.lastEventData).toMatchObject({
      title: "Incident resolved",
      receivedAt: createdAt,
      state: "triggered",
      eventId: "event-1",
    });
    const { container } = render(props.lastEventData?.subtitle);
    expect(container.textContent).toBe("status_changed · SEV2 · resolved · 5m ago");
  });
});
