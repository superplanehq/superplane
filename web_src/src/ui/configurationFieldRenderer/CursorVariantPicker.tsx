import { Check, ChevronDown } from "lucide-react";
import { Button } from "@/components/ui/button";
import type { cursorVariantSelection } from "@/lib/selectableLLMModels";
import { cn } from "@/lib/utils";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/ui/dropdownMenu";

export function CursorVariantPicker({
  variant,
  readOnly,
  triggerClassName,
  onChange,
}: {
  variant: ReturnType<typeof cursorVariantSelection>;
  readOnly?: boolean;
  triggerClassName?: string;
  onChange: (value: string) => void;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild disabled={readOnly}>
        <Button
          type="button"
          variant="outline"
          aria-label={`Grok Build variant: ${variant.label}`}
          className={cn("h-8 w-full justify-between font-normal", triggerClassName)}
        >
          <span className="min-w-0 truncate">Variant · {variant.label}</span>
          <ChevronDown className="size-4 opacity-50" aria-hidden />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="min-w-44">
        {variant.options.map(({ value, label }) => (
          <DropdownMenuItem key={value} onSelect={() => onChange(value)}>
            {label}
            {value === variant.value ? <Check className="ml-auto size-4" aria-hidden /> : null}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
