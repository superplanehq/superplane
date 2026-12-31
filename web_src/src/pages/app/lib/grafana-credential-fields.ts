import type { ConfigurationField, SuperplaneComponentsNode } from "@/api-client";

// Keep the original field paths for flat settings: saved-value markers are bound to those paths.
export function getGrafanaCredentialFields(
  node: Pick<SuperplaneComponentsNode, "component" | "configuration">,
  fields: ConfigurationField[],
): ConfigurationField[] {
  if (node.component !== "grafana.updateHttpSyntheticCheck" && node.component !== "grafana.createHttpSyntheticCheck") {
    return fields;
  }
  const configuration = node.configuration ?? {};
  const sections = ["request", "schedule", "validation"];
  const fieldsByName = new Map<string, ConfigurationField>();
  const flatSections = new Set<string>();
  for (const section of fields) {
    if (!section.name || !sections.includes(section.name)) continue;
    for (const child of section.typeOptions?.object?.schema ?? []) {
      if (!child.name) continue;
      fieldsByName.set(child.name.toLowerCase(), child);
      if (Object.prototype.hasOwnProperty.call(configuration, child.name)) flatSections.add(section.name);
    }
  }
  const aliases = Object.keys(configuration).flatMap((name) => {
    const field = fieldsByName.get(name.toLowerCase());
    return field ? [{ ...field, name, required: false, defaultValue: undefined }] : [];
  });
  if (!aliases.length) return fields;
  return [
    ...fields.map((field) =>
      field.name && flatSections.has(field.name) ? { ...field, defaultValue: undefined } : field,
    ),
    ...aliases,
  ];
}
