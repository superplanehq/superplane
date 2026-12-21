import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";
import type { ConfigurationField } from "@/api-client";
import { useRealtimeValidation } from "./useRealtimeValidation";

const requiredFields: ConfigurationField[] = [{ name: "name", type: "string", required: true }];
const requiredError = { field: "name", message: "This field is required", type: "required" };

describe("useRealtimeValidation", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  it("uses local conditions, skips hidden fields, and retains depth-first error paths", () => {
    const enabledCondition = [{ field: "mode", values: ["enabled"] }];
    const hiddenChild: ConfigurationField = {
      name: "hidden",
      type: "number",
      required: true,
      visibilityConditions: [{ field: "mode", values: ["disabled"] }],
      typeOptions: { number: { min: 2 } },
    };
    const fields: ConfigurationField[] = [
      { type: "string", required: true },
      { name: "before", type: "string", required: true },
      {
        name: "hiddenObject",
        type: "object",
        required: true,
        visibilityConditions: enabledCondition,
        typeOptions: { object: { schema: requiredFields } },
      },
      {
        name: "config",
        type: "object",
        typeOptions: {
          object: {
            schema: [
              {
                name: "first",
                type: "string",
                visibilityConditions: enabledCondition,
                requiredConditions: enabledCondition,
              },
              hiddenChild,
              { ...hiddenChild, name: "hiddenMissing" },
              { name: "optional", type: "string", requiredConditions: [{ field: "mode", values: ["disabled"] }] },
              {
                name: "nested",
                type: "object",
                typeOptions: {
                  object: { schema: [{ name: "count", type: "number", typeOptions: { number: { min: 2 } } }] },
                },
              },
              { name: "last", type: "string", required: true },
            ],
          },
        },
      },
      { name: "missingObject", type: "object", typeOptions: { object: { schema: requiredFields } } },
      { name: "after", type: "number", typeOptions: { number: { max: 4 } } },
    ];
    const values = {
      mode: "disabled",
      hiddenObject: {},
      config: { mode: "enabled", hidden: 1, nested: { count: 1 }, last: null },
      after: 5,
    };
    const { result } = renderHook(() => useRealtimeValidation(fields, values, { validateOnMount: true }));

    expect(result.current.validationErrors).toEqual([
      { field: "before", message: "This field is required", type: "required" },
      { field: "config.first", message: "This field is required", type: "required" },
      { field: "config.nested.count", message: "Value must be at least 2", type: "validation_rule" },
      { field: "config.last", message: "This field is required", type: "required" },
      { field: "after", message: "Value must not exceed 4", type: "validation_rule" },
    ]);
  });

  it.each([
    [undefined, false],
    [null, false],
    ["", false],
    [0, true],
    [false, true],
    [" ", true],
    [[], true],
    [{}, true],
  ])("treats required value %p as valid: %p", (name, valid) => {
    const values = { name };
    const { result } = renderHook(() => useRealtimeValidation(requiredFields, values));

    act(() => {
      expect(result.current.validateNow()).toBe(valid);
    });
    expect(result.current.validationErrors).toEqual(valid ? [] : [requiredError]);
  });

  it.each([
    ["* *", []],
    ["12345 *", []],
    ["0 24 * * *", [{ field: "schedule", message: "Invalid hour value", type: "validation_rule" }]],
  ])("skips incomplete cron input but validates complete input: %s", (schedule, errors) => {
    const fields: ConfigurationField[] = [{ name: "schedule", type: "cron" }];
    const values = { schedule };
    const { result } = renderHook(() => useRealtimeValidation(fields, values, { validateOnMount: true }));

    expect(result.current.validationErrors).toEqual(errors);
  });

  it("returns immediate validity, replaces errors, and cancels pending validation", () => {
    const { result, rerender } = renderHook((values) => useRealtimeValidation(requiredFields, values), {
      initialProps: { name: "" },
    });
    expect(result.current.isValidating).toBe(true);

    act(() => {
      expect(result.current.validateNow()).toBe(false);
    });
    expect(result.current.validationErrors).toEqual([requiredError]);
    expect(result.current.isValidating).toBe(false);
    expect(result.current.isValid).toBe(false);

    rerender({ name: "ready" });
    expect(result.current.isValidating).toBe(true);
    act(() => {
      expect(result.current.validateNow()).toBe(true);
    });
    expect(result.current.validationErrors).toEqual([]);
    expect(result.current.isValidating).toBe(false);
    expect(result.current.isValid).toBe(true);
    expect(vi.getTimerCount()).toBe(0);
  });

  it.each([undefined, 200])("debounces the latest values with delay %p", (debounceMs) => {
    const delay = debounceMs ?? 300;
    const initialValues: Record<string, unknown> = { name: "" };
    const { result, rerender } = renderHook(
      (values: Record<string, unknown>) => useRealtimeValidation(requiredFields, values, { debounceMs }),
      { initialProps: initialValues },
    );
    expect(result.current.isValidating).toBe(true);
    act(() => {
      vi.advanceTimersByTime(delay - 1);
    });
    expect(result.current.validationErrors).toEqual([]);
    expect(result.current.isValidating).toBe(true);
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(result.current.validationErrors).toEqual([requiredError]);
    expect(result.current.isValidating).toBe(false);

    rerender({ name: null });
    act(() => {
      vi.advanceTimersByTime(delay - 1);
    });
    rerender({ name: "latest" });
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(result.current.validationErrors).toEqual([requiredError]);
    expect(result.current.isValidating).toBe(true);
    act(() => {
      vi.advanceTimersByTime(delay - 1);
    });
    expect(result.current.validationErrors).toEqual([]);
    expect(result.current.isValidating).toBe(false);
    expect(result.current.isValid).toBe(true);
  });
});
