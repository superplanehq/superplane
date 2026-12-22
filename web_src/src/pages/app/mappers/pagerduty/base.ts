import type { ExecutionInfo, OutputPayload } from "../types";
import type { Incident, ResourceRef } from "./types";

/**
 * Extracts an incident from execution outputs with proper null checks.
 * Returns null if outputs are missing or empty (e.g., when execution failed with an error).
 */
export function getIncidentFromExecution(execution: ExecutionInfo): Incident | null {
  const outputs = execution.outputs as { default?: OutputPayload[] } | undefined;

  if (!outputs || !outputs.default || outputs.default.length === 0) {
    return null;
  }

  const payload = outputs.default[0].data as { incident?: Incident } | undefined;
  return payload?.incident ?? null;
}

export function getDetailsForIncident(incident: Incident | undefined, agent?: ResourceRef): Record<string, string> {
  const details = getCoreIncidentDetails(incident);
  assignOptionalIncidentDetails(details, incident);
  assignAgentDetails(details, agent);

  return details;
}

function getCoreIncidentDetails(incident: Incident | undefined): Record<string, string> {
  const core = incident ?? {};
  return {
    "Created At": core.created_at ? new Date(core.created_at).toLocaleString() : "-",
    "Updated At": core.updated_at ? new Date(core.updated_at).toLocaleString() : "-",
    ID: core.id || "-",
    Key: core.incident_key || "-",
    Title: core.title || "-",
    Urgency: core.urgency || "-",
    Status: core.status || "-",
    "Incident URL": core.html_url || "-",
  };
}

function assignOptionalIncidentDetails(details: Record<string, string>, incident: Incident | undefined) {
  if (!incident) {
    return;
  }

  if (incident.incident_number) {
    details.Number = incident.incident_number;
  }

  if (incident.service) {
    details.Service = incident.service.summary || "-";
    details["Service URL"] = incident.service.html_url || "-";
  }

  if (incident.escalation_policy) {
    details["Escalation Policy"] = incident.escalation_policy.summary || "-";
    details["Escalation Policy URL"] = incident.escalation_policy.html_url || "-";
  }

  if (incident.assignments) {
    details["Assignments"] = incident.assignments.map((i) => i.assignee.summary).join(", ");
  }

  if (incident.last_status_change_at) {
    details["Last Status Change"] = new Date(incident.last_status_change_at).toLocaleString();
  }

  if (incident.resolved_at) {
    details["Resolved At"] = new Date(incident.resolved_at).toLocaleString();
  }
}

function assignAgentDetails(details: Record<string, string>, agent?: ResourceRef) {
  if (!agent) {
    return;
  }

  details["Agent"] = agent.summary || "-";
  details["Agent URL"] = agent.html_url || "-";
}

/**
 * Builds execution details for PagerDuty incident components.
 * Includes incident details if available, and adds error in the proper format if execution failed.
 * This ensures errors are displayed as key/value pairs, not raw text.
 */
export function buildIncidentExecutionDetails(execution: ExecutionInfo): Record<string, string> {
  const details: Record<string, string> = {};

  // Add execution timestamp
  if (execution.createdAt) {
    details["Executed at"] = new Date(execution.createdAt).toLocaleString();
  }

  // Add incident details if available
  const incident = getIncidentFromExecution(execution);
  if (incident) {
    Object.assign(details, getDetailsForIncident(incident));
  }

  return details;
}
