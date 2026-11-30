import { Link } from "@/components/Link/link";
import { useFactoryConfigurationPolicy } from "@/hooks/useFactoryConfigurationPolicy";
import type { FactoriesFactory } from "@/api-client";

export function FactoryConfigurationNotice({
  factory,
  organizationId,
}: { factory?: FactoriesFactory | null; organizationId?: string } = {}) {
  const policy = useFactoryConfigurationPolicy(factory, organizationId);
  if (!policy.isManaged) return null;

  return (
    <div role="note" className="rounded-md border border-border bg-muted/30 p-3 text-sm">
      <p>{policy.reason}</p>
      <div className="mt-2 flex gap-4">
        {policy.sourceUrl ? (
          <Link href={policy.sourceUrl} target="_blank" rel="noopener noreferrer">
            View source file
          </Link>
        ) : null}
        <Link href={policy.settingsUrl}>GitHub sync settings</Link>
      </div>
    </div>
  );
}
