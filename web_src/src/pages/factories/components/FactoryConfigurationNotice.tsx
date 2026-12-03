import type { FactoriesFactory } from "@/api-client";
import { Link } from "@/components/Link/link";
import { Badge } from "@/components/ui/badge";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import { factoryRouteSegment } from "../lib/factoryKeyResolution";
import { factoryAgentPath } from "../lib/factoryPagePaths";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { cn } from "@/lib/utils";
import { Slot } from "@radix-ui/react-slot";
import { useState, type ComponentProps, type FocusEvent, type PointerEvent, type ReactElement } from "react";

const READ_ONLY_MESSAGE = "YAML manages these settings. Edit the YAML file in GitHub to change them.";

const LOCKED_CONTROLS = [
  "fieldset[disabled] button,fieldset[disabled] input,fieldset[disabled] select,fieldset[disabled] textarea",
  "button:disabled,input:disabled,select:disabled,textarea:disabled,input[readonly],textarea[readonly]",
  "button[aria-disabled=true],[role=combobox][aria-disabled=true],[role=switch][aria-disabled=true]",
  "[role=textbox][aria-readonly=true],.planning-review-code-editor:has(textarea[readonly])",
].join(",");

export function FactoryConfigurationReadOnlyFields({
  children,
  className,
  disabled,
  ...props
}: ComponentProps<"fieldset">) {
  const readOnly = useFactoryConfigurationReadOnly();
  return (
    <FactoryConfigurationReadOnlyTooltip>
      <fieldset disabled={readOnly || disabled} className={cn("min-w-0", className)} {...props}>
        {children}
      </fieldset>
    </FactoryConfigurationReadOnlyTooltip>
  );
}

export function FactoryConfigurationReadOnlyTooltip({ children }: { children: ReactElement }) {
  const readOnly = useFactoryConfigurationReadOnly();
  const [open, setOpen] = useState(false);
  const [anchor, setAnchor] = useState({ x: 0, y: 0 });
  if (!readOnly) return children;

  const showControl = (root: HTMLElement, control: HTMLElement | null) => {
    if (!control) {
      setOpen(false);
      return;
    }
    const bounds = root.getBoundingClientRect();
    const target = (control.closest(".planning-review-code-editor") ?? control).getBoundingClientRect();
    setAnchor({ x: target.left - bounds.left, y: target.top - bounds.top });
    setOpen(true);
  };
  return (
    <Tooltip open={open} onOpenChange={setOpen} disableHoverableContent>
      <TooltipTrigger asChild>
        <Slot
          className="disabled:!pointer-events-auto"
          onPointerLeave={() => setOpen(false)}
          onBlur={() => setOpen(false)}
          onPointerMove={(event: PointerEvent<HTMLElement>) => {
            if (event.defaultPrevented) {
              setOpen(false);
              return;
            }
            event.preventDefault();
            showControl(event.currentTarget, lockedControlAtPointer(event));
          }}
          onFocus={(event: FocusEvent<HTMLElement>) => {
            if (event.defaultPrevented) {
              setOpen(false);
              return;
            }
            event.preventDefault();
            const target = event.target.closest<HTMLElement>(LOCKED_CONTROLS);
            showControl(event.currentTarget, target);
          }}
        >
          {children}
        </Slot>
      </TooltipTrigger>
      <TooltipContent
        className="max-w-xs [&>svg]:hidden"
        side="top"
        align="start"
        alignOffset={anchor.x}
        sideOffset={8 - anchor.y}
      >
        {READ_ONLY_MESSAGE}
      </TooltipContent>
    </Tooltip>
  );
}

function lockedControlAtPointer(event: PointerEvent<HTMLElement>): HTMLElement | null {
  const target = event.target instanceof Element ? event.target.closest<HTMLElement>(LOCKED_CONTROLS) : null;
  if (target) return target;
  // Disabled controls can ignore pointer events, so use their visible bounds.
  const controls = event.currentTarget.querySelectorAll<HTMLElement>(LOCKED_CONTROLS);
  return (
    Array.from(controls).find((control) => {
      const bounds = control.getBoundingClientRect();
      const containsPointer =
        bounds.width > 0 &&
        bounds.height > 0 &&
        event.clientX >= bounds.left &&
        event.clientX <= bounds.right &&
        event.clientY >= bounds.top &&
        event.clientY <= bounds.bottom;
      return containsPointer && visibleThroughAncestors(control, event.clientX, event.clientY);
    }) ?? null
  );
}

function visibleThroughAncestors(control: HTMLElement, x: number, y: number): boolean {
  for (let parent = control.parentElement; parent; parent = parent.parentElement) {
    const style = getComputedStyle(parent);
    const bounds = parent.getBoundingClientRect();
    if (/(auto|scroll|hidden|clip)/.test(style.overflowX) && (x < bounds.left || x > bounds.right)) return false;
    if (/(auto|scroll|hidden|clip)/.test(style.overflowY) && (y < bounds.top || y > bounds.bottom)) return false;
  }
  return true;
}

export function FactoryConfigurationNotice({
  factory,
  organizationId,
}: { factory?: FactoriesFactory | null; organizationId?: string } = {}) {
  const {
    factory: contextFactory,
    configurationSource,
    organizationId: contextOrganizationId,
    routeSegment,
  } = useOptionalFactoriesLayout() ?? {};
  const workspace = factory ?? contextFactory;
  const source = factory?.configurationSource ?? configurationSource ?? workspace?.configurationSource;
  if (!source?.enabled) return null;

  const settingsUrl = `${factoryAgentPath(
    organizationId ?? contextOrganizationId ?? "",
    routeSegment ?? factoryRouteSegment(workspace),
  )}#github-sync`;

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Badge asChild variant="outline" className="font-normal">
          <Link href={settingsUrl}>GitHub sync</Link>
        </Badge>
      </TooltipTrigger>
      <TooltipContent side="bottom" align="start" className="max-w-sm break-words">
        <p>
          This workspace is synced with {source.source?.repository} - {source.source?.branch}.
        </p>
        <p className="mt-1">{READ_ONLY_MESSAGE}</p>
      </TooltipContent>
    </Tooltip>
  );
}
