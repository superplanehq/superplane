import type { ConfigurationCursorVariant } from "@/api-client";
import { ChevronDown } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cursorModelPicker } from "@/lib/cursorModelPicker";
import { CursorModelMenuContent } from "@/ui/CursorModelMenu";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
} from "@/ui/dropdownMenu";

export interface WorkOrderRefinementModelSelection {
  defaultModel: string;
  provider?: string;
  options: Array<{ value: string; label: string; disabled?: boolean; cursorVariants?: ConfigurationCursorVariant[] }>;
  cursorVariant?: string;
  isLoading?: boolean;
}

export function WorkOrderRefinementModelSelect({
  selection,
  model,
  disabled,
  onChange,
}: {
  selection: WorkOrderRefinementModelSelection;
  model: string;
  disabled: boolean;
  onChange: (model: string) => void;
}) {
  const cursor = selection.provider === "cursor" ? cursorRefinementPicker(selection, model) : undefined;
  const label =
    cursor?.display ?? (selection.options.find((option) => option.value === model)?.label || model || "Default");
  const canReset = Boolean(cursor && model);
  const canChoose = !selection.isLoading && (cursor?.options ?? selection.options).length > 0;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="h-8 min-w-0 shrink gap-1 px-2 text-xs font-normal text-muted-foreground"
          aria-label={`Model: ${label}`}
          disabled={disabled || (!canChoose && !canReset)}
        >
          <span className="truncate">{label}</span>
          <ChevronDown className="size-3 shrink-0 opacity-60" aria-hidden />
        </Button>
      </DropdownMenuTrigger>
      {cursor ? (
        <CursorModelMenuContent
          picker={cursor}
          onChange={({ model: next }) => {
            if (model || next !== selection.defaultModel) onChange(next);
          }}
          onReset={canReset ? () => onChange("") : undefined}
        />
      ) : (
        <DropdownMenuContent align="start" side="top">
          <DropdownMenuRadioGroup value={model} onValueChange={onChange}>
            {selection.options.map((option) => (
              <DropdownMenuRadioItem key={option.value} value={option.value} disabled={option.disabled}>
                {option.label}
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuContent>
      )}
    </DropdownMenu>
  );
}

function cursorRefinementPicker(selection: WorkOrderRefinementModelSelection, model: string) {
  const models = selection.options
    .filter((option) => !option.disabled)
    .map(({ value, label, cursorVariants }) => ({ id: value, name: label, cursorVariants }));
  return cursorModelPicker(models, model || selection.defaultModel, {
    modelOnly: true,
    variant: model ? undefined : selection.cursorVariant,
  });
}
