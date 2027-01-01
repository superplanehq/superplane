import { expect, it } from "bun:test";
import type { ConfigurationField } from "@/api-client";
import { getGrafanaCredentialFields, preserveGrafanaFlatSettings } from "./grafana-credential-fields";

it("exposes legacy credentials without adding a seconds field for a saved flat frequency", () => {
  const request: ConfigurationField = {
    name: "request",
    type: "object",
    typeOptions: {
      object: {
        schema: [{ name: "bearerToken", type: "secret-key", sensitive: true }],
      },
    },
  };
  const schedule: ConfigurationField = {
    name: "schedule",
    type: "object",
    typeOptions: {
      object: {
        schema: [{ name: "frequency", label: "Frequency (seconds)", type: "number" }],
      },
    },
  };
  const fields = getGrafanaCredentialFields(
    {
      component: "grafana.updateHttpSyntheticCheck",
      configuration: { bearerToken: { "$superplane.keep": "field:legacy" }, frequency: 60_000 },
    },
    [request, schedule],
  );

  expect(fields.find((field) => field.name === "bearerToken")).toMatchObject({
    type: "secret-key",
    sensitive: true,
  });
  expect(fields.some((field) => field.name === "frequency")).toBe(false);
  const updated = { bearerToken: null };
  const node = { component: "grafana.updateHttpSyntheticCheck", configuration: { frequency: 60_000 } };
  expect(preserveGrafanaFlatSettings(node, fields, updated)).toEqual({ ...updated, frequency: 60_000 });
  expect(preserveGrafanaFlatSettings(node, fields, { schedule: { frequency: 30 } })).toEqual({
    schedule: { frequency: 30 },
  });
});
