import type { FactoriesFactory } from "@/api-client";
import { Link } from "@/components/Link/link";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useOptionalFactoriesLayout, type ResolvedFactoriesLayout } from "../layout/factoriesLayoutContext";
import { factoryRouteSegment } from "../lib/factoryKeyResolution";
import { factoryAgentPath } from "../lib/factoryPagePaths";
import {
  factoryConfigurationFolderUrl,
  factoryConfigurationSourceProvider,
  factoryConfigurationSourceProviderName,
} from "../lib/factoryConfigurationSource";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { cn } from "@/lib/utils";
import { useState, type ComponentProps, type PointerEvent, type ReactElement, type SyntheticEvent } from "react";
import { ExternalLink } from "lucide-react";
import { WorkspaceStatusBadge, workspaceStatusLinkClassName } from "./WorkspaceStatusBadge";

const READ_ONLY_MESSAGE = "YAML manages these settings. Edit the YAML file in the source repository to change them.";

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
  const [anchor, setAnchor] = useState<{ control: HTMLElement; x: number; y: number } | null>(null);
  if (!readOnly) return children;

  const showControl = (event: SyntheticEvent<HTMLElement>) => {
    const control =
      !event.defaultPrevented && event.target instanceof Element
        ? event.target.closest<HTMLElement>(LOCKED_CONTROLS)
        : null;
    event.preventDefault();
    if (!control || !event.currentTarget.contains(control)) {
      if (anchor) setAnchor(null);
      return;
    }
    const target = control.closest<HTMLElement>(".planning-review-code-editor") ?? control;
    if (anchor?.control === target) return;

    const bounds = event.currentTarget.getBoundingClientRect();
    const targetBounds = target.getBoundingClientRect();
    setAnchor({ control: target, x: targetBounds.left - bounds.left, y: targetBounds.top - bounds.top });
  };

  return (
    <Tooltip
      open={Boolean(anchor)}
      onOpenChange={(open: boolean) => {
        if (!open) setAnchor(null);
      }}
      disableHoverableContent
    >
      <TooltipTrigger
        asChild
        className="disabled:!pointer-events-auto [&_:disabled]:!pointer-events-auto"
        onPointerDownCapture={(event: PointerEvent<HTMLElement>) => {
          // Keep hover available, but do not let a disabled button open a menu on pointer down.
          if (event.target instanceof Element && event.target.closest(LOCKED_CONTROLS)?.matches("button")) {
            event.stopPropagation();
          }
        }}
        onPointerOver={(event: PointerEvent<HTMLElement>) => {
          if (event.pointerType !== "touch") showControl(event);
        }}
        // Radix would otherwise open the tooltip anywhere inside the trigger.
        onPointerMove={(event: PointerEvent<HTMLElement>) => event.preventDefault()}
        onFocus={showControl}
        onScrollCapture={() => {
          if (anchor) setAnchor(null);
        }}
      >
        {children}
      </TooltipTrigger>
      {anchor && (
        <TooltipContent
          className="max-w-xs [&>svg]:hidden"
          side="top"
          align="start"
          alignOffset={anchor.x}
          sideOffset={8 - anchor.y}
        >
          {READ_ONLY_MESSAGE}
        </TooltipContent>
      )}
    </Tooltip>
  );
}

function resolveGitHubSyncSettingsUrl(
  organizationId: string | undefined,
  workspace: FactoriesFactory | null | undefined,
  context: ResolvedFactoriesLayout | null,
): string {
  return `${factoryAgentPath(
    organizationId ?? context?.organizationId ?? "",
    context?.routeSegment ?? factoryRouteSegment(workspace),
  )}#github-sync`;
}

export function FactoryConfigurationNotice({
  factory,
  organizationId,
}: { factory?: FactoriesFactory | null; organizationId?: string } = {}) {
  const context = useOptionalFactoriesLayout();
  const workspace = factory ?? context?.factory;
  const source = factory?.configurationSource ?? context?.configurationSource ?? workspace?.configurationSource;
  if (!source?.enabled) return null;
  const configuredSource = source.source;
  const { repository, branch } = configuredSource ?? {};
  const provider = factoryConfigurationSourceProvider(configuredSource);
  const providerName = factoryConfigurationSourceProviderName(configuredSource);
  const folderUrl = factoryConfigurationFolderUrl(configuredSource);
  const settingsUrl = resolveGitHubSyncSettingsUrl(organizationId, workspace, context);

  return (
    <WorkspaceStatusBadge icon={provider} label={`${providerName} sync`}>
      <p className="text-muted-foreground">Edit automation YAML files in the source repository.</p>
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1">
        <dt className="text-muted-foreground">Repository</dt>
        <dd className="break-words">{repository || "Not set"}</dd>
        <dt className="text-muted-foreground">Branch</dt>
        <dd className="break-words">{branch || "Not set"}</dd>
      </dl>
      <div className="grid gap-2 border-t border-border pt-3">
        <Link href={settingsUrl} className={workspaceStatusLinkClassName}>
          Open sync settings
        </Link>
        {folderUrl ? (
          <Link href={folderUrl} target="_blank" rel="noopener noreferrer" className={workspaceStatusLinkClassName}>
            View .superplane folder <ExternalLink aria-hidden="true" className="inline size-3" />
          </Link>
        ) : null}
      </div>
    </WorkspaceStatusBadge>
  );
}
