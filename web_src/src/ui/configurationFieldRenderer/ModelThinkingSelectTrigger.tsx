import { ChevronDown } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { DropdownMenuTrigger } from "@/ui/dropdownMenu";

export const modelTriggerClass =
  "h-8 w-full justify-between !rounded-md border-gray-300 bg-white px-2.5 font-normal shadow-xs dark:border-gray-600/70 dark:bg-gray-800";

type ModelThinkingSelectTriggerProps = {
  testId?: string;
  readOnly?: boolean;
  optionCount: number;
  modelOnly: boolean;
  committedModel: string;
  unavailable: boolean;
  unavailableSeverity: "warning" | "error";
  selectedLabel: string;
  thinkingLabel: string;
  triggerClassName?: string;
};

export function ModelThinkingSelectTrigger({
  testId,
  readOnly,
  optionCount,
  modelOnly,
  committedModel,
  unavailable,
  unavailableSeverity,
  selectedLabel,
  thinkingLabel,
  triggerClassName,
}: ModelThinkingSelectTriggerProps) {
  const canClearSavedModel = modelOnly && Boolean(committedModel);
  return (
    <DropdownMenuTrigger asChild disabled={readOnly || (optionCount === 0 && !canClearSavedModel)}>
      <Button
        type="button"
        variant="outline"
        aria-invalid={(unavailable && unavailableSeverity === "error") || undefined}
        data-testid={testId}
        className={cn(modelTriggerClass, triggerClassName)}
      >
        <span className="min-w-0 truncate">{selectedLabel}</span>
        {modelOnly ? null : <span className="ml-auto shrink-0 text-[11px] text-muted-foreground">{thinkingLabel}</span>}
        <ChevronDown className="size-4 opacity-50" aria-hidden />
      </Button>
    </DropdownMenuTrigger>
  );
}
