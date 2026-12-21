import { ChevronDown } from "lucide-react";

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
  draftStartThinkingOptions,
  resolveDraftStartSelection,
  selectDraftStartModel,
  type DraftStartSelection,
} from "./draftStartModel";
import { draftStartDefaultsStatus, type DraftStartDefaults } from "@/hooks/useDraftStartDefaults";
import { DraftStartSelectionLabel } from "./DraftStartSelectionLabel";
import { CursorModelMenu } from "@/ui/CursorModelMenu";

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
  model,
  thinkingLevel,
  cursorVariant,
  defaults,
  onChange,
  disabled = false,
  appearance = "icon",
}: {
  catalog?: FactoryLineRunnerModels;
  model?: string;
  thinkingLevel?: string;
  cursorVariant?: string;
  defaults: DraftStartDefaults;
  onChange: (next: DraftStartSelection) => void;
  disabled?: boolean;
  appearance?: Appearance;
}) {
  const resolved = resolveDraftStartSelection(
    { model, thinkingLevel, cursorVariant },
    defaults.values ?? {},
    defaults.values ? undefined : draftStartDefaultsStatus(defaults),
    catalog,
  );
  const retryDefaults = retryMissingDefaults(defaults, Boolean(resolved.cursor));
  const showName = appearance !== "icon";
  const savedThinking = defaults.values?.thinkingLevel;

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
        {retryDefaults ? (
          <DropdownMenuItem onSelect={retryDefaults}>Retry Implementation defaults</DropdownMenuItem>
        ) : null}
        {resolved.cursor ? (
          <CursorModelMenu picker={resolved.cursor} inheritsStageDefaults={!model} onChange={onChange} />
        ) : (
          <DropdownMenuValueSub
            label="Model"
            testId="split-run-draft-model-list"
            value={model ?? ""}
            displayedValue={resolved.modelLabel}
            options={resolved.modelOptions}
            onValueChange={(nextModel) =>
              onChange(selectDraftStartModel({ model: nextModel || undefined, thinkingLevel }, catalog))
            }
          />
        )}
        {resolved.showThinking && (
          <DropdownMenuValueSub
            label="Thinking"
            testId="split-run-draft-thinking"
            value={resolved.thinkingOption}
            displayedValue={resolved.thinkingLabel}
            options={draftStartThinkingOptions(model, savedThinking, catalog)}
            onValueChange={(nextThinking) => onChange({ model, thinkingLevel: nextThinking || undefined })}
          />
        )}
        {resolved.canReset ? (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => onChange({})}>Use defaults</DropdownMenuItem>
          </>
        ) : null}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function retryMissingDefaults(defaults: DraftStartDefaults, cursor: boolean) {
  return cursor || defaults.values ? undefined : defaults.retry;
}
