import { expect, it } from "bun:test";
import { cursorModelSettings } from "./cursorModelSettings";

it("offers only Cursor variants that preserve the other settings", () => {
  const standard = "context=256k&fast=false&reasoning_effort=high";
  const large = "context=500k&fast=false&maxMode=true&reasoning_effort=high";
  const fast = "context=256k&fast=true&reasoning_effort=high";
  const extra = "context=500k&fast=false&maxMode=true&reasoning_effort=xhigh";
  const variants = [standard, large, fast, extra].map((id) => ({ id, isDefault: id === standard }));

  const initial = cursorModelSettings(variants);
  expect(initial?.map((field) => field.key)).toEqual(["fast", "context"]);
  expect(initial?.find((field) => field.key === "context")?.options).toEqual([
    { label: "256K", value: standard },
    { label: "500K", value: large },
  ]);

  const expanded = cursorModelSettings(variants, large);
  expect(expanded?.find((field) => field.label === "Effort")?.options).toEqual([
    { label: "High", value: large },
    { label: "Extra High", value: extra },
  ]);
  expect(expanded?.some((field) => field.key === "fast")).toBe(false);
});

it("falls back to the variant list if a choice needs two settings to change together", () => {
  const variants = [{ id: "context=256k&fast=false", isDefault: true }, { id: "context=500k&fast=true" }];
  expect(cursorModelSettings(variants)).toBeUndefined();
});
