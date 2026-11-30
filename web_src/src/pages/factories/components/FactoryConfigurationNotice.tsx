import { Link } from "@/components/Link/link";
import { Badge } from "@/components/ui/badge";
import { useFactoryConfigurationPolicy } from "@/hooks/useFactoryConfigurationPolicy";
import { Popover, PopoverContent, PopoverTrigger } from "@/ui/popover";
import type { FactoriesFactory } from "@/api-client";

export function FactoryConfigurationNotice({
  factory,
  organizationId,
}: { factory?: FactoriesFactory | null; organizationId?: string } = {}) {
  const policy = useFactoryConfigurationPolicy(factory, organizationId);
  if (!policy.isManaged) return null;

  return (
    <Popover>
      <Badge asChild variant="outline" className="font-normal">
        <PopoverTrigger>GitHub managed</PopoverTrigger>
      </Badge>
      <PopoverContent align="start" aria-label="GitHub configuration" className="space-y-3 text-sm">
        <p>{policy.reason}</p>
        <div className="flex flex-col items-start gap-2">
          {policy.sourceUrl ? (
            <Link href={policy.sourceUrl} target="_blank" rel="noopener noreferrer">
              View source file
            </Link>
          ) : null}
          <Link href={policy.settingsUrl}>GitHub sync settings</Link>
        </div>
      </PopoverContent>
    </Popover>
  );
}
