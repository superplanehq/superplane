import React from "react";
import { Check, ChevronDown } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Text } from "@/components/Text/text";
import { useSelectablePickerModels } from "@/hooks/useSelectablePickerModels";
import { useClaudeSubscriptionAccess } from "@/hooks/useClaudeSubscriptionAccess";
import { useOrganizationWorkspaceUsage } from "@/hooks/useOrganizationWorkspaceUsage";
import { cursorModelPicker } from "@/lib/cursorModelPicker";
import { HOSTED_MODEL_ALL_PROVIDERS, shortClaudeModelLabel } from "@/lib/hostedLLMModels";
import {
  byokRunnerModelOptions,
  cursorCatalogMessage,
  defaultByokRunnerModel,
  hostedSelectableLLMModelKey,
  normalizeSuperPlaneModelValue,
  SELECTABLE_LLM_SOURCE_BYOK,
  SELECTABLE_LLM_SOURCE_HOSTED,
  SELECTABLE_LLM_SOURCE_SUBSCRIPTION,
  selectableLLMModelLabelFromKey,
  selectableLLMModelsForProvider,
  type SelectableLLMModel,
} from "@/lib/selectableLLMModels";
import { toTestId } from "@/lib/testID";
import {
  CODEX_THINKING_LEVELS,
  THINKING_LEVEL_KEY,
  THINKING_LEVELS,
  THINKING_LEVEL_MAX,
  THINKING_LEVEL_XHIGH,
  normalizeThinkingLevel,
  visibleThinkingLevelLabel,
} from "@/lib/thinkingLevel";
import { cn } from "@/lib/utils";
import { CursorModelSelect } from "@/ui/CursorModelMenu";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/ui/dropdownMenu";
import { DropdownMenuValueSub } from "@/ui/dropdownMenu/DropdownMenuValueSub";
import type { FieldRendererProps } from "./types";
import { CursorVariantPicker } from "./CursorVariantPicker";
import { StringFieldRenderer } from "./StringFieldRenderer";

const modelTriggerClass =
  "h-8 w-full justify-between !rounded-md border-gray-300 bg-white px-2.5 font-normal shadow-xs dark:border-gray-600/70 dark:bg-gray-800";

export const HostedModelFieldRenderer: React.FC<FieldRendererProps> = (props) => {
  const provider = props.field.typeOptions?.hostedModel?.provider ?? "";
  if (provider === HOSTED_MODEL_ALL_PROVIDERS) {
    return <SuperPlaneModelField {...props} />;
  }
  if (provider === "cursor") return <SubscriptionModelField {...props} provider="cursor" />;
  if (provider !== "") {
    const credentials = props.allValues?.credentials;
    if (
      (provider === "openai" || provider === "anthropic") &&
      typeof credentials === "object" &&
      credentials !== null &&
      "source" in credentials &&
      credentials.source === "subscription"
    ) {
      return provider === "anthropic" ? (
        <ClaudeSubscriptionModelField {...props} />
      ) : (
        <SubscriptionModelField {...props} provider="openai" />
      );
    }
    return <ProviderBYOKModelField {...props} />;
  }
  return <StringFieldRenderer {...props} />;
};

function SuperPlaneModelField({
  field,
  value,
  onChange,
  onValuesChange,
  allValues,
  organizationId,
  factoryId,
  readOnly = false,
  triggerClassName,
  modelOnly = false,
}: FieldRendererProps) {
  const selection = useSelectablePickerModels(organizationId, [SELECTABLE_LLM_SOURCE_HOSTED], factoryId);
  const usage = useOrganizationWorkspaceUsage(organizationId ?? "");
  const status = modelFieldStatus(organizationId, selection.isLoading || usage.isLoading, selection.isError);
  if (status) {
    return status;
  }
  if (selection.models.length === 0 && !value) {
    return (
      <Text className="text-sm text-gray-500 dark:text-gray-400">
        No SuperPlane models are available. Select models in Workspace Models or ask an administrator to configure a
        provider.
      </Text>
    );
  }

  const options = selection.models.map((model) => ({ value: model.key, label: model.label }));
  const current = normalizeSuperPlaneModelValue(typeof value === "string" ? value : "");
  const selected = superPlanePickerValue(
    current,
    hostedSelectableLLMModelKey(usage.data?.defaultHostedProvider ?? "", usage.data?.defaultHostedModel ?? ""),
    options,
  );

  return (
    <ModelThinkingSelect
      fieldName={field.name}
      model={selected}
      committedModel={current}
      thinkingLevel={normalizeThinkingLevel(allValues?.[THINKING_LEVEL_KEY])}
      placeholder={field.placeholder || "Instance SuperPlane agent model"}
      readOnly={readOnly}
      options={options}
      modelOnly={modelOnly}
      triggerClassName={triggerClassName}
      onCommit={(nextModel, nextThinking) =>
        commitModelAndThinking(field.name, nextModel, nextThinking, onChange, onValuesChange)
      }
    />
  );
}

function superPlanePickerValue(current: string, defaultKey: string, models: Array<{ value: string }>): string {
  if (current !== "") {
    return current;
  }
  if (models.some((model) => model.value === defaultKey)) {
    return defaultKey;
  }
  return "";
}

/** Copy and controls that differ between the member subscriptions. */
const SUBSCRIPTION_MODEL_FIELDS = {
  cursor: {
    empty: cursorCatalogMessage("ready"),
    unavailable:
      "The saved Grok Build model is unavailable. Select another model or refresh models in Settings → Subscriptions → Grok Build.",
  },
  openai: {
    empty: "No ChatGPT models are available. Connect ChatGPT and select models in Workspace Models.",
    unavailable: "Your Codex account cannot run this model. Choose an available model here or for a specific task.",
  },
  anthropic: {
    empty: "No Claude models are available. Connect Claude in your account settings.",
    unavailable:
      "Your Claude subscription cannot run this model. Choose an available model here or for a specific task.",
  },
} as const;

function ClaudeSubscriptionModelField(props: FieldRendererProps) {
  const access = useClaudeSubscriptionAccess(props.organizationId);
  if (access.message) return <Text role="status">{access.message}</Text>;
  if (!access.enabled) {
    return (
      <Text className="text-sm text-muted-foreground">Choose an available credential source to select a model.</Text>
    );
  }
  return <SubscriptionModelField {...props} provider="anthropic" />;
}

function SubscriptionModelField(props: FieldRendererProps & { provider: keyof typeof SUBSCRIPTION_MODEL_FIELDS }) {
  const copy = SUBSCRIPTION_MODEL_FIELDS[props.provider];
  const selection = useSelectablePickerModels(
    props.organizationId,
    [SELECTABLE_LLM_SOURCE_SUBSCRIPTION],
    props.factoryId,
  );
  const status = modelFieldStatus(props.organizationId, selection.isLoading, selection.isError);
  if (status) return status;
  const models = selection.models.filter((model) => model.provider.id === props.provider);
  const current = typeof props.value === "string" ? props.value : "";
  const cursor = props.provider === "cursor";
  const empty = cursor ? cursorCatalogMessage(selection.catalogStatus, true, "default owner") : copy.empty;
  if (models.length === 0 && current === "") {
    return (
      <Text role="status" className="text-sm text-gray-500 dark:text-gray-400">
        {empty}
      </Text>
    );
  }
  if (cursor)
    return (
      <CursorModelField
        {...props}
        current={current}
        models={models}
        effectiveDefaultModelId={selection.effectiveDefaultModelId}
        unavailable={models.length ? copy.unavailable : empty}
      />
    );
  const usesClaudeThinking = props.provider === "anthropic";
  const reportedLevels = (model: string) =>
    model === "" ? selection.defaultThinkingLevels : models.find((entry) => entry.model.id === model)?.thinkingLevels;
  const savedThinking = props.allValues?.[THINKING_LEVEL_KEY];
  const thinkingLevel =
    usesClaudeThinking && typeof savedThinking === "string" ? savedThinking : normalizeThinkingLevel(savedThinking);
  const options = models.map((model) => ({ value: model.model.id, label: model.model.name }));
  if (usesClaudeThinking && !props.modelOnly) {
    options.unshift({ value: "", label: "Default" });
  }
  return (
    <ModelThinkingSelect
      fieldName={props.field.name}
      model={current}
      committedModel={current}
      thinkingLevel={thinkingLevel}
      savedThinkingLabel={usesClaudeThinking ? claudeThinkingLabel(thinkingLevel) : undefined}
      placeholder="Default"
      readOnly={props.readOnly}
      options={options}
      modelOnly={Boolean(props.modelOnly)}
      thinkingOptions={usesClaudeThinking ? claudeThinkingOptions(reportedLevels(current)) : CODEX_THINKING_LEVELS}
      unavailableSeverity="warning"
      unavailableMessage={copy.unavailable}
      triggerClassName={props.triggerClassName}
      onCommit={(model, thinking) => {
        const nextThinking =
          usesClaudeThinking && model !== current
            ? claudeThinkingAfterModelChange(thinking, reportedLevels(model))
            : thinking;
        commitModelAndThinking(props.field.name, model, nextThinking, props.onChange, props.onValuesChange);
      }}
    />
  );
}

function CursorModelField(
  props: FieldRendererProps & {
    models: SelectableLLMModel[];
    current: string;
    effectiveDefaultModelId?: string;
    unavailable: string;
  },
) {
  const { models, current, allValues, onValuesChange, field, readOnly, triggerClassName } = props;
  const defaultModel = models.find(({ model }) => model.id === props.effectiveDefaultModelId);
  const selected = current ? models.find(({ model }) => model.id === current) : defaultModel;
  const saved = typeof allValues?.cursorVariant === "string" ? allValues.cursorVariant : "";
  const picker = cursorModelPicker(
    models.map(({ model, cursorVariants }) => ({ ...model, cursorVariants })),
    selected?.model.id ?? current,
    { variant: saved, modelOnly: !onValuesChange },
  );
  const { variant } = picker;
  const commit = (model: string, cursorVariant?: string) => {
    if (!onValuesChange || !field.name) return props.onChange(model || undefined);
    onValuesChange({
      [field.name]: model || undefined,
      cursorVariant: cursorVariant || undefined,
      thinkingLevel: undefined,
    });
  };
  return (
    <>
      <CursorModelSelect
        triggerTestId={modelFieldTestId(field.name, "model")}
        menuTestId={modelFieldTestId(field.name, "model-list")}
        triggerClassName={cn(modelTriggerClass, triggerClassName)}
        disabled={readOnly}
        inherited={!current && Boolean(defaultModel)}
        picker={picker}
        onChange={({ model, cursorVariant }) => commit(model, cursorVariant)}
        onReset={current && defaultModel ? () => commit("") : undefined}
      />
      {current && !selected && (
        <Text role="status" className="text-sm text-amber-700 dark:text-amber-400">
          {props.unavailable}
        </Text>
      )}
      {variant.visible && (
        <CursorVariantPicker
          variant={variant}
          readOnly={readOnly}
          triggerClassName={triggerClassName}
          onChange={(value) => commit(picker.id, value)}
        />
      )}
      {selected && variant.unavailable ? (
        <Text role="status" className="text-sm text-amber-700 dark:text-amber-400">
          The saved Grok Build variant is unavailable. Select a model or variant.
        </Text>
      ) : null}
    </>
  );
}

function claudeThinkingAfterModelChange(thinking: string, reportedLevels?: string[]) {
  const level = thinking.trim().toLowerCase();
  // Claude execution requires reported support for advanced effort levels.
  const supported = reportedLevels?.includes(level) ?? (level !== THINKING_LEVEL_XHIGH && level !== THINKING_LEVEL_MAX);
  return supported ? thinking : "";
}

function claudeThinkingLabel(level: string) {
  return visibleThinkingLevelLabel(level) ?? (level || THINKING_LEVELS[0].label);
}

function claudeThinkingOptions(levels?: string[]) {
  return [THINKING_LEVELS[0], ...(levels ?? []).map((value) => ({ value, label: claudeThinkingLabel(value) }))];
}

function ProviderBYOKModelField({
  field,
  value,
  onChange,
  onValuesChange,
  allValues,
  organizationId,
  factoryId,
  readOnly = false,
  triggerClassName,
  modelOnly = false,
}: FieldRendererProps) {
  const selection = useSelectablePickerModels(organizationId, [SELECTABLE_LLM_SOURCE_BYOK], factoryId);
  const status = modelFieldStatus(organizationId, selection.isLoading, selection.isError);
  if (status) {
    return status;
  }

  const { provider, current, shown, options } = byokFieldSelection({ field, value, allValues }, selection.models);
  if (options.length === 0 && current === "") {
    return (
      <Text className="text-sm text-gray-500 dark:text-gray-400">
        No models are available for this provider. Select models in Workspace Models or connect a provider in
        Integrations.
      </Text>
    );
  }

  return (
    <ModelThinkingSelect
      fieldName={field.name}
      model={shown}
      committedModel={current.trim() === "" ? current : shown}
      thinkingLevel={normalizeThinkingLevel(allValues?.[THINKING_LEVEL_KEY])}
      placeholder={field.placeholder || "Select a model"}
      readOnly={readOnly}
      options={options}
      modelOnly={modelOnly}
      thinkingOptions={provider === "openai" ? CODEX_THINKING_LEVELS : THINKING_LEVELS}
      triggerClassName={triggerClassName}
      onCommit={(nextModel, nextThinking) =>
        commitModelAndThinking(field.name, nextModel, nextThinking, onChange, onValuesChange)
      }
    />
  );
}

function byokFieldSelection(
  { field, value, allValues }: Pick<FieldRendererProps, "field" | "value" | "allValues">,
  models: SelectableLLMModel[],
) {
  const provider = byokModelProvider(field.typeOptions?.hostedModel?.provider ?? "", allValues?.llmProvider);
  const providerModels = selectableLLMModelsForProvider(models, provider);
  const current = typeof value === "string" ? value : "";
  const resolved = defaultByokRunnerModel(
    current,
    provider,
    providerModels.map((model) => model.model.id),
  );
  const options = byokRunnerModelOptions(providerModels).map((option) => ({
    value: option.value,
    label: shortClaudeModelLabel(option.value) ?? option.label,
  }));
  return { provider, current, shown: resolved ?? current, options };
}

function commitModelAndThinking(
  fieldName: string | undefined,
  model: string,
  thinkingLevel: string,
  onChange: (next: unknown) => void,
  onValuesChange?: (patch: Record<string, unknown>) => void,
) {
  const modelValue = model || undefined;
  const thinkingValue = thinkingLevel || undefined;
  if (onValuesChange && fieldName) {
    onValuesChange({ [fieldName]: modelValue, [THINKING_LEVEL_KEY]: thinkingValue });
    return;
  }
  onChange(modelValue);
}

function ModelThinkingSelect({
  fieldName,
  model,
  committedModel,
  thinkingLevel,
  savedThinkingLabel,
  placeholder,
  readOnly,
  options,
  modelOnly,
  thinkingOptions = THINKING_LEVELS,
  unavailableSeverity = "error",
  unavailableMessage = "Select an available model to replace the saved model.",
  triggerClassName,
  onCommit,
}: {
  fieldName?: string;
  model: string;
  committedModel: string;
  thinkingLevel: string;
  savedThinkingLabel?: string;
  placeholder: string;
  readOnly?: boolean;
  options: Array<{ value: string; label: string }>;
  modelOnly: boolean;
  thinkingOptions?: ReadonlyArray<{ value: string; label: string }>;
  unavailableSeverity?: "warning" | "error";
  unavailableMessage?: string;
  triggerClassName?: string;
  onCommit: (model: string, thinkingLevel: string) => void;
}) {
  const { unavailable, label: selectedLabel } = modelSelectionLabel(model, options, placeholder);
  const thinkingLabel =
    savedThinkingLabel ?? thinkingOptions.find((level) => level.value === thinkingLevel)?.label ?? "Default";
  const modelListTestId = modelFieldTestId(fieldName, "model-list");
  const thinkingTestId = modelFieldTestId(fieldName, "thinking");

  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild disabled={readOnly || (options.length === 0 && !(modelOnly && committedModel))}>
          <Button
            type="button"
            variant="outline"
            aria-invalid={(unavailable && unavailableSeverity === "error") || undefined}
            data-testid={modelFieldTestId(fieldName, "model")}
            className={cn(modelTriggerClass, triggerClassName)}
          >
            <span className="min-w-0 truncate">{selectedLabel}</span>
            {modelOnly ? null : (
              <span className="ml-auto shrink-0 text-[11px] text-muted-foreground">{thinkingLabel}</span>
            )}
            <ChevronDown className="size-4 opacity-50" aria-hidden />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" className="min-w-44" data-testid={modelOnly ? modelListTestId : undefined}>
          {modelOnly && committedModel ? (
            <DropdownMenuItem onSelect={() => onCommit("", thinkingLevel)}>Use default model</DropdownMenuItem>
          ) : null}
          {modelOnly
            ? options.map((option) => (
                <DropdownMenuItem key={option.value} onSelect={() => onCommit(option.value, thinkingLevel)}>
                  {option.label}
                  {option.value === model ? <Check className="ml-auto size-4" aria-hidden /> : null}
                </DropdownMenuItem>
              ))
            : [
                <DropdownMenuValueSub
                  key="model"
                  label="Model"
                  testId={modelListTestId}
                  value={model}
                  options={options}
                  onValueChange={(nextModel) => onCommit(nextModel, thinkingLevel)}
                />,
                <DropdownMenuValueSub
                  key="thinking"
                  label="Thinking"
                  testId={thinkingTestId}
                  value={thinkingLevel}
                  displayedValue={savedThinkingLabel}
                  options={[...thinkingOptions]}
                  disabled={unavailable}
                  onValueChange={(nextThinking) => onCommit(committedModel, nextThinking)}
                />,
              ]}
        </DropdownMenuContent>
      </DropdownMenu>
      {unavailable ? (
        <Text
          role={unavailableSeverity === "warning" ? "status" : "alert"}
          className={cn(
            "text-sm",
            unavailableSeverity === "warning" ? "text-amber-700 dark:text-amber-400" : "text-content-error",
          )}
        >
          {unavailableMessage}
        </Text>
      ) : null}
    </>
  );
}

function modelSelectionLabel(model: string, options: Array<{ value: string; label: string }>, placeholder: string) {
  const selected = options.find((option) => option.value === model);
  if (selected) return { unavailable: false, label: selected.label };
  if (model === "") return { unavailable: false, label: placeholder };
  const savedLabel = shortClaudeModelLabel(model) ?? selectableLLMModelLabelFromKey(model);
  return { unavailable: true, label: `${savedLabel} (unavailable)` };
}

function modelFieldTestId(fieldName: string | undefined, control: string) {
  return fieldName ? toTestId(`field-${fieldName}-hosted-${control}`) : undefined;
}

/** OpenCode agents store llmProvider "custom" while the component field still says openrouter. */
function byokModelProvider(fieldProvider: string, llmProvider: unknown): string {
  if (typeof llmProvider === "string" && llmProvider.trim() === "custom") {
    return "custom";
  }
  return fieldProvider;
}

function modelFieldStatus(organizationId: string | undefined, isLoading: boolean, isError: boolean) {
  if (!organizationId) {
    return <div className="text-sm text-red-500 dark:text-red-400">This field requires organization context.</div>;
  }
  if (isLoading) {
    return <Text className="text-sm text-gray-500 dark:text-gray-400">Loading models...</Text>;
  }
  if (isError) {
    return <Text className="text-sm text-gray-500 dark:text-gray-400">Unable to load models. Try again.</Text>;
  }
  return null;
}
