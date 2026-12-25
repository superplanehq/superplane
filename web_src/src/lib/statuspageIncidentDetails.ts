import { formatRelativeTime } from "./timezone";

interface StatuspageIncidentUpdate {
  id?: string;
  status?: string;
  body?: string;
  created_at?: string;
}

export interface StatuspageIncident {
  id?: string;
  name?: string;
  status?: string;
  impact?: string;
  shortlink?: string;
  created_at?: string;
  updated_at?: string;
  page_id?: string;
  incident_updates?: StatuspageIncidentUpdate[];
}

type GetDetailsForIncidentOptions = {
  componentName?: string;
  execution?: { createdAt: string };
};

/**
 * Returns human-readable execution details for a Statuspage incident.
 * API returns incident_updates in chronological order; last element is latest.
 * Timestamp and timeline vary by component: create (Created At, no timeline),
 * get (Fetched At, with timeline), update (Updated At, with timeline).
 */
export function getDetailsForIncident(
  incident: StatuspageIncident,
  options?: GetDetailsForIncidentOptions,
): Record<string, string> {
  const componentName = options?.componentName;
  const details = getTimestampDetailsForIncident(incident, componentName, options?.execution?.createdAt);

  details["ID"] = stringOrDash(incident?.id);
  details["Name"] = stringOrDash(incident?.name);
  details["Status"] = stringOrDash(incident?.status);
  details["Impact"] = stringOrDash(incident?.impact);
  details["Incident URL"] = stringOrDash(incident?.shortlink);

  // Timeline only for get and update, omit completely for create
  if (componentName === "statuspage.createIncident") {
    return details;
  }

  const updates = incident?.incident_updates;
  if (!updates || updates.length === 0) {
    details["Updates"] = "No updates recorded";
    return details;
  }

  details["Updates"] = updates
    .map((update) => {
      const status = stringOrDash(update.status);
      const timestamp = update.created_at ? formatRelativeTime(update.created_at, true) : "-";
      const comment = stringOrDash(update.body?.trim());
      return `${status} (${timestamp}): ${comment}`;
    })
    .join(" | ");

  return details;
}

function getTimestampDetailsForIncident(
  incident: StatuspageIncident,
  componentName: string | undefined,
  executionCreatedAt: string | undefined,
): Record<string, string> {
  const details: Record<string, string> = {};

  // Select a single timestamp. Omit it when no eligible source exists.
  if (componentName === "statuspage.createIncident" && incident?.created_at) {
    details["Created At"] = new Date(incident.created_at).toLocaleString();
  } else if (componentName === "statuspage.getIncident" && executionCreatedAt) {
    details["Fetched At"] = new Date(executionCreatedAt).toLocaleString();
  } else if (componentName === "statuspage.updateIncident" && incident?.updated_at) {
    details["Updated At"] = new Date(incident.updated_at).toLocaleString();
  } else if (!componentName && incident?.created_at) {
    details["Created At"] = new Date(incident.created_at).toLocaleString();
  } else if (executionCreatedAt) {
    details["Started At"] = new Date(executionCreatedAt).toLocaleString();
  }

  return details;
}

function stringOrDash(value?: string | null): string {
  if (value === undefined || value === null || value === "") {
    return "-";
  }
  return value;
}
