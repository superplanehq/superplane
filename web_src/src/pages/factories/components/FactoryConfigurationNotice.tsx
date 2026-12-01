import type { FactoriesFactory } from "@/api-client";
import { Link } from "@/components/Link/link";
import { Badge } from "@/components/ui/badge";
import { Popover, PopoverContent, PopoverTrigger } from "@/ui/popover";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import { factoryRouteSegment } from "../lib/factoryKeyResolution";
import { factoryAgentPath } from "../lib/factoryPagePaths";
import { factoryConfigurationSourceFileUrl } from "../lib/factoryConfigurationSource";

export function FactoryConfigurationNotice({
  factory,
  organizationId,
}: { factory?: FactoriesFactory | null; organizationId?: string } = {}) {
  const context = useOptionalFactoriesLayout();
  const workspace = factory ?? context?.factory;
  const source = factory?.configurationSource ?? context?.configurationSource ?? workspace?.configurationSource;
  if (!source?.enabled) return null;

  const sourceUrl = factoryConfigurationSourceFileUrl(source.source);
  const settingsUrl = `${factoryAgentPath(
    organizationId ?? context?.organizationId ?? "",
    context?.routeSegment ?? factoryRouteSegment(workspace),
  )}#github-sync`;

  return (
    <Popover>
      <Badge asChild variant="outline" className="font-normal">
        <PopoverTrigger>GitHub sync</PopoverTrigger>
      </Badge>
      <PopoverContent align="start" aria-label="GitHub configuration" className="space-y-3 text-sm">
        <p className="break-words">
          {source.source?.repository} · {source.source?.branch}
        </p>
        <p>A successful sync can overwrite manual changes to fields declared in YAML.</p>
        <div className="flex flex-col items-start gap-2">
          {sourceUrl ? (
            <Link href={sourceUrl} target="_blank" rel="noopener noreferrer">
              View source file
            </Link>
          ) : null}
          <Link href={settingsUrl}>GitHub sync settings</Link>
        </div>
      </PopoverContent>
    </Popover>
  );
}
