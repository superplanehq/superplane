import { describe, expect, it } from "bun:test";
import type { ConfigurationField } from "@/api-client";
import {
  filterVisibleConfiguration,
  isFieldRequired,
  isFieldVisible,
  parseDefaultValues,
  validateFieldForSubmission,
} from "@/lib/components";

function buildField(overrides: Partial<ConfigurationField> = {}): ConfigurationField {
  return {
    name: "field",
    type: "string",
    ...overrides,
  };
}

describe("components visibility helpers", () => {
  it("evaluates field visibility with exact and wildcard matches", () => {
    const field = buildField({
      visibilityConditions: [
        { field: "provider", values: ["github"] },
        { field: "token", values: ["*"] },
      ],
    });

    expect(isFieldVisible(field, { provider: "github", token: "secret" })).toBe(true);
    expect(isFieldVisible(field, { provider: "github", token: "" })).toBe(false);
  });

  it("treats boolean true/false as the string values 'true'/'false'", () => {
    // Boolean config fields gate dependents via values: ["true"] (e.g. memory
    // components list mode). The helper stringifies the actual value before
    // comparing, so JSON booleans satisfy these conditions.
    const field = buildField({
      visibilityConditions: [{ field: "iterateList", values: ["true"] }],
    });

    expect(isFieldVisible(field, { iterateList: true })).toBe(true);
    expect(isFieldVisible(field, { iterateList: false })).toBe(false);
    expect(isFieldVisible(field, { iterateList: "true" })).toBe(true);
    expect(isFieldVisible(field, {})).toBe(false);
  });

  it("filters hidden nested fields from objects and lists", () => {
    const fields: ConfigurationField[] = [
      buildField({ name: "provider" }),
      buildField({
        name: "config",
        type: "object",
        typeOptions: {
          object: {
            schema: [
              buildField({ name: "visibleChild" }),
              buildField({
                name: "hiddenChild",
                visibilityConditions: [{ field: "provider", values: ["github"] }],
              }),
            ],
          },
        },
      }),
      buildField({
        name: "items",
        type: "list",
        typeOptions: {
          list: {
            itemDefinition: {
              schema: [
                buildField({ name: "always" }),
                buildField({
                  name: "gated",
                  visibilityConditions: [{ field: "kind", values: ["enabled"] }],
                }),
              ],
            },
          },
        },
      }),
    ];

    expect(
      filterVisibleConfiguration(
        {
          provider: "gitlab",
          config: {
            visibleChild: "yes",
            hiddenChild: "no",
          },
          items: [
            { always: "a", kind: "enabled", gated: "keep" },
            { always: "b", kind: "disabled", gated: "drop" },
          ],
        },
        fields,
      ),
    ).toEqual({
      provider: "gitlab",
      config: {
        visibleChild: "yes",
      },
      items: [{ always: "a", gated: "keep" }, { always: "b" }],
    });
  });

  it("keeps thinkingLevel next to a hosted-model field", () => {
    expect(
      filterVisibleConfiguration({ model: "claude-sonnet-4-6", thinkingLevel: "high", extra: "drop" }, [
        buildField({ name: "model", type: "hosted-model" }),
      ]),
    ).toEqual({ model: "claude-sonnet-4-6", thinkingLevel: "high" });
  });

  it("keeps protected legacy Grafana settings when editing a visible field", () => {
    const bearerToken = { "$superplane.keep": "field:token" };
    const basicAuth = { "$superplane.keep": "field:auth" };
    expect(
      filterVisibleConfiguration({ syntheticCheck: "new-check", bearerToken, basicAuth }, [
        buildField({ name: "syntheticCheck" }),
      ]),
    ).toEqual({ syntheticCheck: "new-check", bearerToken, basicAuth });
  });

  it("evaluates required conditions", () => {
    const alwaysRequired = buildField({ required: true });
    const conditionallyRequired = buildField({
      requiredConditions: [{ field: "provider", values: ["github", "gitlab"] }],
    });

    expect(isFieldRequired(alwaysRequired, {})).toBe(true);
    expect(isFieldRequired(conditionallyRequired, { provider: "github" })).toBe(true);
    expect(isFieldRequired(conditionallyRequired, { provider: "slack" })).toBe(false);
  });
});

describe("components value parsing and validation", () => {
  describe("cron submission validation", () => {
    const field = buildField({ type: "cron" });
    const invalidCharacters = "Invalid characters. Use only: numbers, *, ,, -, / and day names";

    it.each([
      "0 * * * *",
      "59 * * * *",
      "* 0 * * *",
      "* 23 * * *",
      "* * 1 * *",
      "* * 31 * *",
      "* * * 1 *",
      "* * * 12 *",
      "* * * * 0",
      "* * * * 6",
      "0 * * * * *",
      "59 * * * * *",
      "* 0 * * * *",
      "* 59 * * * *",
      "* * 0 * * *",
      "* * 23 * * *",
      "* * * 1 * *",
      "* * * 31 * *",
      "* * * * 1 *",
      "* * * * 12 *",
      "* * * * * 0",
      "* * * * * 6",
    ])("accepts inclusive numeric boundaries in %s", (expression) => {
      expect(validateFieldForSubmission(field, expression)).toEqual([]);
    });

    it.each([
      ["60 * * * *", "Invalid minute/second value"],
      ["* 24 * * *", "Invalid hour value"],
      ["* * 0 * *", "Invalid day value"],
      ["* * 32 * *", "Invalid day value"],
      ["* * * 0 *", "Invalid month value"],
      ["* * * 13 *", "Invalid month value"],
      ["* * * * 7", "Invalid day of week value"],
      ["60 * * * * *", "Invalid minute/second value"],
      ["* 60 * * * *", "Invalid minute/second value"],
      ["* * 24 * * *", "Invalid hour value"],
      ["* * * 0 * *", "Invalid day value"],
      ["* * * 32 * *", "Invalid day value"],
      ["* * * * 0 *", "Invalid month value"],
      ["* * * * 13 *", "Invalid month value"],
      ["* * * * * 7", "Invalid day of week value"],
    ])("rejects the numeric boundary in %s", (expression, error) => {
      expect(validateFieldForSubmission(field, expression)).toEqual([error]);
    });

    it.each([
      "* * * * *",
      "* * * * * *",
      "1,90 * * * *",
      "0-99 * * * *",
      "*/5 * * * *",
      "60/2 * * * *",
      "0 9 * JAN MON",
      "UPPER * * * *",
      "59A * * * *",
      "0 0X10 * * *",
      "-1 -1 -1 -1 -1",
      "-1 -1 -1 -1 -1 -1",
      " \t0   9  31 * *\n",
    ])("preserves accepted syntax in %s", (expression) => {
      expect(validateFieldForSubmission(field, expression)).toEqual([]);
    });

    it.each([undefined, null, ""])("skips validation for an absent or empty value: %s", (value) => {
      expect(validateFieldForSubmission(field, value)).toEqual([]);
    });

    it.each([
      [" \t\n ", "Cron expression cannot be empty"],
      ["x", "Cron expression too short"],
      ["* * * *", "Expected 5 or 6 fields, got 4"],
      ["* * * * * * *", "Expected 5 or 6 fields, got 7"],
      ["0 9 * jan mon", invalidCharacters],
      ["0 9 * * ?", invalidCharacters],
      ["60A * * * *", "Invalid minute/second value"],
      ["60 x * * *", "Invalid minute/second value"],
      ["60 x * * * *", "Invalid minute/second value"],
      ["x 24 * * *", invalidCharacters],
      ["0 24 0 * *", "Invalid hour value"],
      ["0 0 24 0 * *", "Invalid hour value"],
      ["60 x * *", "Expected 5 or 6 fields, got 4"],
    ])("preserves the first validation error for %s", (expression, error) => {
      expect(validateFieldForSubmission(field, expression)).toEqual([error]);
    });
  });

  it("validates cron and number submission values", () => {
    expect(validateFieldForSubmission(buildField({ type: "cron" }), "bad")).toEqual(["Cron expression too short"]);
    expect(validateFieldForSubmission(buildField({ type: "cron" }), "0 9 31 * *")).toEqual([]);
    expect(validateFieldForSubmission(buildField({ type: "cron" }), "0 24 * * *")).toEqual(["Invalid hour value"]);
    expect(
      validateFieldForSubmission(
        buildField({
          type: "number",
          typeOptions: { number: { min: 2, max: 4 } },
        }),
        1,
      ),
    ).toEqual(["Value must be at least 2"]);
    expect(
      validateFieldForSubmission(
        buildField({
          type: "number",
          typeOptions: { number: { min: 2, max: 4 } },
        }),
        5,
      ),
    ).toEqual(["Value must not exceed 4"]);
  });

  it("parses default values according to field type", () => {
    expect(
      parseDefaultValues([
        buildField({ name: "count", type: "number", defaultValue: "3" }),
        buildField({ name: "enabled", type: "boolean", defaultValue: "true" }),
        buildField({ name: "items", type: "multi-select", defaultValue: '["a","b"]' }),
        buildField({ name: "single", type: "multi-select", defaultValue: "a" }),
        buildField({ name: "config", type: "object", defaultValue: '{"ok":true}' }),
        buildField({ name: "badObject", type: "object", defaultValue: "not-json" }),
        buildField({ name: "timezone", type: "timezone", defaultValue: "current" }),
        buildField({ name: "raw", type: "string", defaultValue: "value" }),
        buildField({ name: "empty", type: "string" }),
      ]),
    ).toEqual({
      count: 3,
      enabled: true,
      items: ["a", "b"],
      single: ["a"],
      config: { ok: true },
      badObject: {},
      timezone: (-new Date().getTimezoneOffset() / 60).toString(),
      raw: "value",
    });
  });
});
