import type { FactoriesFactory } from "@/api-client";
import { Link } from "@/components/Link/link";
import { Badge } from "@/components/ui/badge";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import { factoryRouteSegment } from "../lib/factoryKeyResolution";
import { factoryAgentPath } from "../lib/factoryPagePaths";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { cn } from "@/lib/utils";
import { useState, type PointerEvent, type ReactNode } from "react";

const READ_ONLY_MESSAGE = "YAML manages these settings. Edit the YAML file in GitHub to change them.";

export function FactoryConfigurationReadOnlyNotice() {
  const readOnly = useFactoryConfigurationReadOnly();
  if (!readOnly) return null;
  return (
    <p role="note" className="text-[12px] text-muted-foreground">
      {READ_ONLY_MESSAGE}
    </p>
  );
}

export function FactoryConfigurationReadOnlyFields({
  children,
  className,
}: {
  children: ReactNode;
  className?: string;
}) {
  const readOnly = useFactoryConfigurationReadOnly();
  const [open, setOpen] = useState(false);
  const [hoverPoint, setHoverPoint] = useState<{ x: number; y: number }>();
  const fields = (
    <fieldset
      disabled={readOnly}
      tabIndex={readOnly ? 0 : undefined}
      aria-label={readOnly ? "YAML-managed settings" : undefined}
      className={cn("min-w-0", readOnly && "[&_:disabled]:pointer-events-none", className)}
      onPointerMove={(event: PointerEvent<HTMLFieldSetElement>) => {
        if (!readOnly) return;
        const bounds = event.currentTarget.getBoundingClientRect();
        setHoverPoint({ x: event.clientX - bounds.left, y: event.clientY - bounds.top });
        setOpen(true);
      }}
      onFocus={() => setHoverPoint(undefined)}
    >
      {children}
    </fieldset>
  );
  if (!readOnly) return fields;
  return (
    <Tooltip open={open} onOpenChange={setOpen}>
      <TooltipTrigger asChild>{fields}</TooltipTrigger>
      <TooltipContent
        className="max-w-xs [&>svg]:hidden"
        side="top"
        align="start"
        alignOffset={hoverPoint?.x ?? 0}
        // Keep the message near the hovered setting in large, scrollable groups.
        sideOffset={hoverPoint ? 8 - hoverPoint.y : 6}
      >
        {READ_ONLY_MESSAGE}
      </TooltipContent>
    </Tooltip>
  );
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
        This workspace is synced with {source.source?.repository} - {source.source?.branch}.
      </TooltipContent>
    </Tooltip>
  );
}
