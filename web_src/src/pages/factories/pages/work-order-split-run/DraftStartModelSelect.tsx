import { ChevronDown } from "lucide-react";
import { useMemo } from "react";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@/ui/dropdownMenu";
import { DropdownMenuValueSub } from "@/ui/dropdownMenu/DropdownMenuValueSub";

import type { FactoryLineRunnerModels } from "@/hooks/useFactoryLineRunnerModels";

import {
  draftStartDefaultModelLabel,
  draftStartModelOptions,
  draftStartSupportsFastMode,
  draftStartThinkingOptions,
  resolveDraftStartSelection,
  selectDraftStartModel,
  type DraftStartSelection,
} from "./draftStartModel";
import { draftStartDefaultsStatus, type DraftStartDefaults } from "@/hooks/useDraftStartDefaults";
import { DraftStartSelectionLabel } from "./DraftStartSelectionLabel";
import { TaskFastModeMenuItem, type TaskFastModeScope } from "../../TaskFastModeMenuItem";

type Appearance = "icon" | "labeled" | "ghost";

const TRIGGER_VARIANT: Record<Appearance, "default" | "outline" | "ghost"> = {
  icon: "default",
  labeled: "outline",
  ghost: "ghost",
};

const TRIGGER_CLASS: Record<Appearance, string> = {
  icon: "rounded-md rounded-l-none",
  labeled: "!rounded-none h-7 gap-1.5 border-0 bg-background text-xs shadow-none",
  ghost: "gap-1.5 text-muted-foreground hover:text-foreground",
};

/**
 * Picks the runner model and thinking for Start. Use the saved owner's
 * catalog, or the caller's catalog when the task has no owner.
 * `icon` is the chevron fused to Start,
 * `labeled` the capsule segment, `ghost` the quiet control on the refine
 * strip settings row. Closed labeled and ghost triggers show the model name
 * and the thinking word when one is chosen.
 */
export function DraftStartModelSelect({
  catalog,
  task,
  model,
  thinkingLevel,
  defaults,
  onChange,
  disabled = false,
  appearance = "icon",
}: {
  catalog?: FactoryLineRunnerModels;
  task?: TaskFastModeScope;
  model?: string;
  thinkingLevel?: string;
  defaults: DraftStartDefaults;
  onChange: (next: DraftStartSelection) => void;
  disabled?: boolean;
  appearance?: Appearance;
}) {
  const models = catalog?.models;
  const modelOptions = useMemo(() => draftStartModelOptions(models), [models]);
  const resolved = resolveDraftStartSelection(
    { model, thinkingLevel },
    defaults.values ?? {},
    modelOptions,
    defaults.values ? undefined : draftStartDefaultsStatus(defaults),
    catalog,
  );
  const showName = appearance !== "icon";
  const defaultModelLabel = draftStartDefaultModelLabel(defaults.values, modelOptions);
  const savedThinking = defaults.values?.thinkingLevel;
  const supportsFastMode = draftStartSupportsFastMode(model ?? defaults.values?.model, catalog);

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          size={showName ? "sm" : "icon-xs"}
          variant={TRIGGER_VARIANT[appearance]}
          aria-label={resolved.accessibleLabel}
          data-testid="split-run-draft-model"
          disabled={disabled}
          className={cn(
            TRIGGER_CLASS[appearance],
            appearance === "ghost" && "gap-1 text-[13px] font-normal",
            "min-w-0 max-w-full",
          )}
        >
          {showName ? <DraftStartSelectionLabel resolved={resolved} /> : null}
          <ChevronDown className={showName ? "size-3 opacity-60" : "size-3.5"} aria-hidden />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" side="top" className="min-w-44 max-w-[calc(100vw-1rem)]">
        {!defaults.values ? (
          <DropdownMenuItem onSelect={defaults.retry}>Retry Implementation defaults</DropdownMenuItem>
        ) : null}
        <DropdownMenuValueSub
          label="Model"
          testId="split-run-draft-model-list"
          value={model ?? ""}
          displayedValue={resolved.modelLabel}
          options={[{ value: "", label: defaultModelLabel }, ...modelOptions]}
          onValueChange={(nextModel) =>
            onChange(selectDraftStartModel({ model: nextModel || undefined, thinkingLevel }, catalog))
          }
        />
        <DropdownMenuValueSub
          label="Thinking"
          testId="split-run-draft-thinking"
          value={resolved.thinkingOption}
          displayedValue={resolved.thinkingLabel}
          options={draftStartThinkingOptions(model, savedThinking, catalog)}
          onValueChange={(nextThinking) => onChange({ model, thinkingLevel: nextThinking || undefined })}
        />
        {resolved.hasOverrides ? (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => onChange({})}>Use defaults</DropdownMenuItem>
          </>
        ) : null}
        {supportsFastMode && task ? <TaskFastModeMenuItem {...task} /> : null}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
