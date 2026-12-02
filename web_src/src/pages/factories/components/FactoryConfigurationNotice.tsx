import type { FactoriesFactory } from "@/api-client";
import { Link } from "@/components/Link/link";
import { Badge } from "@/components/ui/badge";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import { factoryRouteSegment } from "../lib/factoryKeyResolution";
import { factoryAgentPath } from "../lib/factoryPagePaths";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";

export function FactoryConfigurationReadOnlyNotice() {
  const readOnly = useFactoryConfigurationReadOnly();
  if (!readOnly) return null;
  return (
    <p role="note" className="text-[12px] text-muted-foreground">
      YAML manages these settings. Edit the YAML file in GitHub to change them.
    </p>
  );
}

export function FactoryConfigurationNotice({
  factory,
  organizationId,
}: { factory?: FactoriesFactory | null; organizationId?: string } = {}) {
  const context = useOptionalFactoriesLayout();
  const workspace = factory ?? context?.factory;
  const source = factory?.configurationSource ?? context?.configurationSource ?? workspace?.configurationSource;
  if (!source?.enabled) return null;

  const settingsUrl = `${factoryAgentPath(
    organizationId ?? context?.organizationId ?? "",
    context?.routeSegment ?? factoryRouteSegment(workspace),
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
