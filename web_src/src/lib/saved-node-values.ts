import type { ConfigurationField, SuperplaneComponentsNode } from "@/api-client";

const keepMarkerKey = "$superplane.keep";

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function isSavedNodeValue(value: unknown): boolean {
  return isRecord(value) && typeof value[keepMarkerKey] === "string";
}

export function isLegacySavedNodeValue(value: unknown): boolean {
  return isRecord(value) && typeof value[keepMarkerKey] === "string" && value[keepMarkerKey].startsWith("field:");
}

function nestedFieldSchema(field: ConfigurationField | undefined): ConfigurationField[] | undefined {
  return field?.typeOptions?.object?.schema ?? field?.typeOptions?.list?.itemDefinition?.schema;
}

export function omitCopiedNodeSettings(node: SuperplaneComponentsNode, fields?: ConfigurationField[]) {
  if (isSavedNodeValue(node.configuration)) {
    return { node: { ...node, configuration: undefined }, omitted: "configuration" as const };
  }

  let omitted: "sensitive" | undefined;
  const strip = (value: unknown, schema?: ConfigurationField[]): unknown => {
    if (Array.isArray(value)) return value.map((item) => strip(item, schema)).filter((item) => item !== undefined);
    if (isSavedNodeValue(value)) {
      omitted = "sensitive";
      return undefined;
    }
    if (!isRecord(value)) return value;

    const result: Record<string, unknown> = Object.create(null);
    for (const [key, child] of Object.entries(value)) {
      const field = schema?.find((candidate) => candidate.name === key);
      if (field?.sensitive) {
        omitted = "sensitive";
        continue;
      }
      const next = strip(child, nestedFieldSchema(field));
      if (next !== undefined) result[key] = next;
    }
    return result;
  };

  const configuration = strip(node.configuration, fields);
  return { node: { ...node, configuration: isRecord(configuration) ? configuration : undefined }, omitted };
}

export function copiedNodeSettingsNotice(omitted: "configuration" | "sensitive" | undefined): string | undefined {
  if (omitted === "configuration") return "The copy omits settings for one or more nodes. Review the copy before use.";
  if (omitted === "sensitive") return "The copy omits sensitive values. Set the required values before use.";
  return undefined;
}
