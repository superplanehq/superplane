import type { FactoriesFactoryLlmModel } from "@/api-client";
import { cursorVariantSelection } from "@/lib/selectableLLMModels";
import { cursorModelSettings, cursorModelSuffix } from "./cursorModelSettings";

export const CURSOR_MODEL_GROUPS = { native: "Grok Build Models", other: "Other Models" } as const;

export function cursorModelGroup(id: string) {
  if (id === "auto-smart" || id === "default" || id === "auto") return "";
  return /^(grok|composer)([-.:]|$)/i.test(id) ? CURSOR_MODEL_GROUPS.native : CURSOR_MODEL_GROUPS.other;
}

type PickerOptions = { variant?: string; modelOnly?: boolean };

function modelOptions(
  models: FactoriesFactoryLlmModel[],
  selected: string,
  variant: string | undefined,
  mergeAuto: boolean,
) {
  const hasSmart = models.some(({ id }) => id === "auto-smart");
  const autoLabels = new Map(
    hasSmart
      ? [
          ["auto", "Auto (standard)"],
          ["default", "Classic Auto"],
        ]
      : [],
  );
  const names = new Map<string, number>();
  for (const { id, name } of models) {
    if (!id || !cursorModelGroup(id)) continue;
    names.set(name || id, (names.get(name || id) ?? 0) + 1);
  }
  return models.flatMap(({ id, name, cursorVariants }) => {
    if (!id || (mergeAuto && id === "default")) return [];
    const group = cursorModelGroup(id);
    const value = (id === selected && variant) || cursorVariants?.find((entry) => entry.isDefault)?.id;
    const suffix = id === "default" ? "Cost" : cursorModelSuffix(value);
    const display = group ? name || id : (autoLabels.get(id) ?? "Auto");
    const label = group && (names.get(display) ?? 0) > 1 ? `${display} (${id})` : display;
    return [{ value: id, label, suffix, group }];
  });
}

// Classic Auto uses a separate model ID for Cost. Keep the smart modes that
// this owner can select, including when the catalog has no native Cost mode.
function autoModeField(
  requested: string,
  variant: string | undefined,
  variants: FactoriesFactoryLlmModel["cursorVariants"],
) {
  const options = (variants ?? []).flatMap(({ id, name }) => {
    if (!id) return [];
    const mode = /^optimize_for=[^&]+$/.test(id) && cursorModelSuffix(id);
    return [{ value: id, label: mode || name || id }];
  });
  const smartDefault = variants?.find((entry) => entry.isDefault)?.id;
  if (!smartDefault) options.unshift({ value: "auto-smart", label: "Balance" });
  options.push({ value: "default", label: "Cost" });
  const value = requested === "default" ? requested : variant || smartDefault || requested;
  return { key: "autoModel", label: "Optimize For", value, options };
}

// Cursor exposes classic Auto as a separate model. Keep the stored ID until
// the user picks another mode, and never alias a missing or excluded model.
function resolveAuto(models: FactoriesFactoryLlmModel[], requested: string, { variant, modelOnly }: PickerOptions) {
  const smart = models.find((model) => model.id === "auto-smart");
  const mergeAuto =
    !modelOnly &&
    Boolean(smart) &&
    models.some((model) => model.id === "default") &&
    !smart?.cursorVariants?.some((entry) => entry.id === "optimize_for=cost");
  if (!smart || !mergeAuto || (requested !== "default" && requested !== "auto-smart"))
    return { id: requested, variant, mergeAuto };

  const mode = requested === "default" ? "optimize_for=cost" : variant;
  const autoField = autoModeField(requested, variant, smart.cursorVariants);
  return { id: "auto-smart", variant: mode, autoField, mergeAuto };
}

function pickerSettings(models: FactoriesFactoryLlmModel[], requested: string, config: PickerOptions) {
  const { id, variant, autoField, mergeAuto } = resolveAuto(models, requested, config);
  const selected = models.find((model) => model.id === id);
  const variants = config.modelOnly ? undefined : selected?.cursorVariants;
  const saved = config.modelOnly || (autoField && requested === "default") ? undefined : variant;
  const fields = autoField ? [autoField] : cursorModelSettings(variants, saved);
  const fallback = cursorVariantSelection(variants, saved);
  return { id, fields, fallback, mergeAuto, variant: fallback.unavailable ? undefined : variant };
}

export function cursorModelPicker(models: FactoriesFactoryLlmModel[], requested: string, config: PickerOptions = {}) {
  const { id, fields, fallback, variant, mergeAuto } = pickerSettings(models, requested, config);
  const options = modelOptions(models, id, variant, mergeAuto);
  const current = options.find((option) => option.value === id);
  const suffix = fallback.unavailable ? fallback.label : current?.suffix;
  const label = current?.label ?? (id ? `${id} (unavailable)` : "Select a model");
  return {
    id,
    request: { model: requested, cursorVariant: config.modelOnly ? undefined : config.variant || undefined },
    label,
    display: suffix ? `${label} ${suffix}` : label,
    suffix,
    options,
    fields: fields ?? [],
    variant: { ...fallback, visible: !fields?.length && fallback.visible },
  };
}
