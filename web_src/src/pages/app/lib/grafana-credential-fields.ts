import type { ConfigurationField, SuperplaneComponentsNode } from "@/api-client";

// Keep the original field paths for flat settings: saved-value markers are bound to those paths.
export function getGrafanaCredentialFields(
  node: Pick<SuperplaneComponentsNode, "component" | "configuration">,
  fields: ConfigurationField[],
): ConfigurationField[] {
  if (!isGrafanaSyntheticCheck(node)) return fields;
  const configuration = node.configuration ?? {};
  const request = fields.find((field) => field.name === "request");
  const credentials = (request?.typeOptions?.object?.schema ?? []).filter(isGrafanaCredentialField);
  const aliases = Object.keys(configuration).flatMap((name) => {
    const field = credentials.find((child) => child.name?.toLowerCase() === name.toLowerCase());
    return field ? [{ ...field, name, required: false, defaultValue: undefined }] : [];
  });
  if (!aliases.length) return fields;
  return [...fields.map((field) => (field === request ? { ...field, defaultValue: undefined } : field)), ...aliases];
}

function isGrafanaCredentialField(field: ConfigurationField): boolean {
  return field.name === "basicAuth" || field.name === "bearerToken";
}

// The editor filters out fields without controls. Keep legacy settings in their original units and paths.
export function preserveGrafanaFlatSettings(
  node: Pick<SuperplaneComponentsNode, "component" | "configuration">,
  fields: ConfigurationField[],
  updated: Record<string, unknown>,
): Record<string, unknown> {
  if (!isGrafanaSyntheticCheck(node)) return updated;
  const saved = node.configuration ?? {};
  const flatSettings: Record<string, unknown> = {};
  for (const section of fields) {
    if (!section.name || !["request", "schedule", "validation"].includes(section.name)) continue;
    if (hasOwn(saved, section.name) || hasOwn(updated, section.name)) continue;
    for (const child of section.typeOptions?.object?.schema ?? []) {
      if (child.name && !isGrafanaCredentialField(child) && hasOwn(saved, child.name)) {
        flatSettings[child.name] = saved[child.name];
      }
    }
  }
  return { ...flatSettings, ...updated };
}

function hasOwn(settings: Record<string, unknown>, name: string): boolean {
  return Object.prototype.hasOwnProperty.call(settings, name);
}

function isGrafanaSyntheticCheck(node: Pick<SuperplaneComponentsNode, "component">): boolean {
  return node.component === "grafana.updateHttpSyntheticCheck" || node.component === "grafana.createHttpSyntheticCheck";
}
