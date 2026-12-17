import { Check, Search, ChevronDown } from "lucide-react";
import { useRef, useState, type KeyboardEvent } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { compareModelLabels } from "@/lib/hostedLLMModels";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuPortal,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
} from "@/ui/dropdownMenu";
import { DropdownMenuValueSub } from "@/ui/dropdownMenu/DropdownMenuValueSub";
import { CURSOR_MODEL_GROUPS, type cursorModelPicker } from "@/lib/cursorModelPicker";

type CursorMenuProps = {
  picker: ReturnType<typeof cursorModelPicker>;
  layout?: "submenu" | "mobile" | "field";
  inheritsStageDefaults?: boolean;
  onChange: (next: { model: string; cursorVariant?: string }) => void;
};

const itemClass = "cursor-pointer text-[13px]";
const labelClass = "text-xs font-normal text-muted-foreground";

function focusCursorModelSearch(event: Event) {
  const menu = event.currentTarget;
  if (!(menu instanceof HTMLElement)) return;
  const input = menu.querySelector<HTMLInputElement>("[data-cursor-model-search]");
  if (!input) return;
  event.preventDefault();
  input.focus({ preventScroll: true });
}

function cursorMenuStep(event: KeyboardEvent<HTMLDivElement>) {
  return event.key === "ArrowUp" || (event.key === "Tab" && event.shiftKey) ? -1 : 1;
}

function navigateCursorMenu(event: KeyboardEvent<HTMLDivElement>) {
  if (!(event.target instanceof HTMLElement) || event.target.closest('[role="menu"]') !== event.currentTarget) return;
  const selector =
    '[data-cursor-model-search], :is([role="menuitem"], [role="menuitemcheckbox"]):not([aria-disabled="true"])';
  const items = Array.from(event.currentTarget.querySelectorAll<HTMLElement>(selector));
  const search = event.currentTarget.querySelector("[data-cursor-model-search]");
  const index = items.indexOf(event.target);
  if (!search || index < 0 || !["ArrowDown", "ArrowUp", "Tab"].includes(event.key)) return;
  const step = cursorMenuStep(event);
  const next = items[index + step];
  if (event.key !== "Tab" && event.target !== search && next !== search) return;
  event.preventDefault();
  event.stopPropagation();
  const wrap = event.key === "Tab" || event.key === "ArrowUp" ? items.at(step === 1 ? 0 : -1) : undefined;
  (next ?? wrap)?.focus();
}

export function CursorModelListDropdownContent({
  searchOnEntry = true,
  ...props
}: React.ComponentProps<typeof DropdownMenuContent> & { searchOnEntry?: boolean }) {
  return (
    <DropdownMenuContent
      {...props}
      onEntryFocus={searchOnEntry ? focusCursorModelSearch : undefined}
      onKeyDownCapture={searchOnEntry ? navigateCursorMenu : props.onKeyDownCapture}
    />
  );
}

export function CursorModelSelect({
  picker,
  triggerTestId,
  menuTestId,
  triggerClassName,
  disabled,
  inherited,
  onReset,
  onChange,
}: Omit<CursorMenuProps, "layout"> & {
  triggerTestId?: string;
  menuTestId?: string;
  triggerClassName?: string;
  disabled?: boolean;
  inherited?: boolean;
  onReset?: () => void;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild disabled={disabled || (!picker.options.length && !onReset)}>
        <Button
          type="button"
          variant="outline"
          data-testid={triggerTestId}
          className={cn("h-8 w-full justify-between px-2.5 font-normal", triggerClassName)}
        >
          <span className="min-w-0 truncate">
            {picker.display}
            {inherited && " (Default)"}
          </span>
          <ChevronDown className="size-4 opacity-50" aria-hidden />
        </Button>
      </DropdownMenuTrigger>
      <CursorModelMenuContent testId={menuTestId} picker={picker} onChange={onChange} onReset={onReset} />
    </DropdownMenu>
  );
}

export function CursorModelMenuContent({
  testId,
  onReset,
  ...props
}: Omit<CursorMenuProps, "layout"> & { testId?: string; onReset?: () => void }) {
  return (
    <CursorModelListDropdownContent
      align="start"
      className="flex max-h-[min(30rem,var(--radix-dropdown-menu-content-available-height))] w-[max(16rem,var(--radix-dropdown-menu-trigger-width))] max-w-[calc(100vw-1rem)] flex-col rounded-xl"
      data-testid={testId}
    >
      <CursorModelMenu {...props} layout="field" />
      {onReset && (
        <>
          <DropdownMenuSeparator />
          <DropdownMenuItem className={itemClass} onSelect={onReset}>
            Use default model
          </DropdownMenuItem>
        </>
      )}
    </CursorModelListDropdownContent>
  );
}

export function CursorModelMenu({ picker, layout = "submenu", inheritsStageDefaults, onChange }: CursorMenuProps) {
  const settings = picker.variant.visible
    ? [{ key: "variant", label: "Variant", value: picker.variant.value, options: picker.variant.options }]
    : picker.fields;
  const list = <CursorModelList picker={picker} layout={layout} onChange={onChange} />;
  return (
    <>
      {settings.map((field) => {
        const displayedValue = inheritsStageDefaults
          ? "Stage defaults"
          : field.key === "autoModel" && picker.variant.unavailable
            ? picker.variant.label
            : undefined;
        const setVariant = (value: string) => {
          if (field.key === "autoModel" && (value === "default" || value === "auto-smart")) {
            onChange({ model: value });
            return;
          }
          onChange({ model: picker.id, cursorVariant: value || undefined });
        };
        const toggle = field.key === "fast" && field.options.find((option) => option.value !== field.value);
        if (!inheritsStageDefaults && toggle && field.options.length === 2) {
          const fast = new URLSearchParams(field.value).get("fast") === "true";
          return (
            <DropdownMenuItem
              key={field.key}
              className={itemClass}
              role="menuitemcheckbox"
              aria-checked={fast}
              onSelect={(event) => {
                event.preventDefault();
                setVariant(toggle.value);
              }}
            >
              Fast
              <Switch
                className="pointer-events-none ml-auto origin-right scale-75"
                checked={fast}
                tabIndex={-1}
                aria-hidden
              />
            </DropdownMenuItem>
          );
        }
        if (layout === "mobile") {
          return (
            <DropdownMenuGroup key={field.key} aria-label={field.label}>
              <DropdownMenuLabel className={labelClass}>
                {field.label}
                {displayedValue && `: ${displayedValue}`}
              </DropdownMenuLabel>
              {field.options.map((option) => (
                <DropdownMenuItem key={option.value} className={itemClass} onSelect={() => setVariant(option.value)}>
                  {option.label}
                  {!inheritsStageDefaults && option.value === field.value && (
                    <Check className="ml-auto size-3.5" aria-hidden />
                  )}
                </DropdownMenuItem>
              ))}
            </DropdownMenuGroup>
          );
        }
        return (
          <DropdownMenuValueSub
            key={field.key}
            testId={field.key === "variant" && layout === "submenu" ? "split-run-draft-variant" : undefined}
            label={field.label}
            displayedValue={displayedValue}
            options={field.options}
            value={inheritsStageDefaults ? undefined : field.value}
            onValueChange={setVariant}
          />
        );
      })}
      {!picker.variant.visible && picker.variant.options.length > 1 && picker.request.cursorVariant && (
        <DropdownMenuItem
          className={itemClass}
          onSelect={(event) => {
            if (layout === "submenu") event.preventDefault();
            onChange({ model: picker.request.model });
          }}
        >
          Use default variant
        </DropdownMenuItem>
      )}
      {settings.length > 0 && <DropdownMenuSeparator />}
      {layout !== "submenu" ? (
        list
      ) : (
        <DropdownMenuSub>
          <DropdownMenuSubTrigger
            className={`${itemClass} [&>svg:last-child]:ml-0`}
            data-testid="split-run-draft-model-list"
          >
            Model
            <span className="ml-auto truncate text-muted-foreground">{picker.label}</span>
          </DropdownMenuSubTrigger>
          <DropdownMenuPortal>
            <DropdownMenuSubContent
              onEntryFocus={focusCursorModelSearch}
              onKeyDownCapture={navigateCursorMenu}
              className="flex max-h-[min(26rem,var(--radix-dropdown-menu-content-available-height))] w-60 max-w-[calc(100vw-1rem)] flex-col rounded-xl"
            >
              {list}
            </DropdownMenuSubContent>
          </DropdownMenuPortal>
        </DropdownMenuSub>
      )}
    </>
  );
}

function CursorModelList({ picker, layout, onChange }: CursorMenuProps) {
  const [query, setQuery] = useState("");
  const results = useRef<HTMLDivElement>(null);
  const needle = query.trim().toLowerCase();
  const matches = picker.options.filter(({ value, label, suffix }) =>
    `${label} ${suffix} ${value}`.toLowerCase().includes(needle),
  );
  return (
    <>
      <div className="flex items-center gap-2 border-b px-2 py-1 text-muted-foreground">
        <Search className="size-3.5 shrink-0" aria-hidden />
        <Input
          data-cursor-model-search
          aria-label="Search models"
          placeholder="Search models"
          className="h-7 border-0 bg-transparent! p-0 text-[13px] text-foreground"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "Escape") return;
            event.stopPropagation();
            if (event.key === "Enter") {
              event.preventDefault();
              results.current?.querySelector<HTMLElement>('[role="menuitem"]')?.click();
            }
          }}
        />
      </div>
      <div
        ref={results}
        className="min-h-0 divide-y overflow-y-auto overscroll-contain [scrollbar-width:thin] max-sm:max-h-60"
      >
        {["", CURSOR_MODEL_GROUPS.native, CURSOR_MODEL_GROUPS.other].map((group) => {
          const items = matches.filter((option) => option.group === group);
          if (!items.length) return null;
          if (group === CURSOR_MODEL_GROUPS.native) items.sort((a, b) => compareModelLabels(b.label, a.label));
          return (
            <DropdownMenuGroup key={group} aria-label={group || "Auto"} className="py-1">
              {group && <DropdownMenuLabel className={labelClass}>{group}</DropdownMenuLabel>}
              {items.map(({ value, label, suffix }) => (
                <DropdownMenuItem
                  key={value}
                  className={itemClass}
                  onSelect={(event) => {
                    if (layout === "submenu") event.preventDefault();
                    if (picker.id === value && !picker.variant.unavailable) {
                      onChange(picker.request);
                      return;
                    }
                    onChange({ model: value });
                  }}
                >
                  <span className="min-w-0 flex-1 break-words">
                    {label}
                    {suffix && <span className="text-muted-foreground"> {suffix}</span>}
                  </span>
                  {picker.id === value && <Check className="size-3.5" aria-hidden />}
                </DropdownMenuItem>
              ))}
            </DropdownMenuGroup>
          );
        })}
        {!matches.length && <p className="p-3 text-sm text-muted-foreground">No matching models.</p>}
      </div>
    </>
  );
}
