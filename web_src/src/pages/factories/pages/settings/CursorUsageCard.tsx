import { ExternalLink, RefreshCw } from "lucide-react";

import type { MeCursorConnection, MeDescribeCursorUsageResponse } from "@/api-client";
import { Button } from "@/components/ui/button";
import { useCursorUsage } from "@/hooks/useCursorUsage";
import { useTimeHasPassed } from "@/hooks/useTimeHasPassed";
import { formatAbsolute } from "@/lib/datetime";
import { remainingPercent } from "@/lib/subscriptionUsage";
import { FactorySettingsCard } from "./FactorySettingsCard";

const recovery = new Map([
  ["cursor_quota", "The last run reached a Grok Build limit. Check your plan usage and try again later."],
  ["cursor_connection", "The last run could not access Grok Build. Reconnect Grok Build before you retry the task."],
  ["cursor_model", "The last run could not use the selected model. Refresh models and select an available model."],
  ["cursor_retry", "The last Grok Build run failed. Try again later."],
]);

type CursorUsageCardProps = {
  organizationId: string;
  memberId: string;
  connection: MeCursorConnection;
};

export function CursorUsageCard({ organizationId, memberId, connection }: CursorUsageCardProps) {
  const usage = useCursorUsage(organizationId, memberId, connection);
  const guidance = usage.isSuccess ? recovery.get(usage.data.lastFailureReason ?? "") : undefined;

  return (
    <FactorySettingsCard
      title="Your Grok Build usage"
      action={
        <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <Button
            variant="outline"
            size="sm"
            aria-label="Refresh usage"
            title="Refresh usage"
            disabled={usage.isFetching}
            onClick={() => void usage.refetch()}
          >
            <RefreshCw className={usage.isFetching ? "size-3.5 animate-spin" : "size-3.5"} aria-hidden />
          </Button>
          <Button asChild variant="outline" size="sm">
            <a href="https://cursor.com/dashboard/usage" target="_blank" rel="noopener noreferrer">
              View plan usage in Grok Build <ExternalLink className="size-3.5" aria-hidden />
            </a>
          </Button>
        </div>
      }
    >
      <div className="space-y-2 text-[13px]">
        {usage.isPending ? <p role="status">Loading Grok Build usage…</p> : null}
        {usage.isError ? (
          <div className="flex flex-wrap items-center gap-2">
            <p role="alert">SuperPlane could not load Grok Build usage.</p>
            <Button variant="outline" size="sm" onClick={() => void usage.refetch()}>
              Try again
            </Button>
          </div>
        ) : null}
        {usage.isSuccess ? <CursorPlan usage={usage.data} /> : null}
        {guidance ? <p>{guidance}</p> : null}
      </div>
    </FactorySettingsCard>
  );
}

type PlanUsage = Pick<MeDescribeCursorUsageResponse, "planUsedPercent" | "planPeriodEnd">;

export function CursorPlan({ usage, summary = false }: { usage: PlanUsage; summary?: boolean }) {
  const { planUsedPercent, planPeriodEnd } = usage;
  const expired = useTimeHasPassed(planPeriodEnd);
  const remaining = remainingPercent(planUsedPercent);
  if (remaining == null || !planPeriodEnd || expired) {
    return <p className="text-muted-foreground">Plan usage unavailable.</p>;
  }

  const label = remaining.toLocaleString("en-US", { maximumFractionDigits: 1 });
  const balance = (
    <div className="flex flex-wrap items-center justify-between gap-2">
      <span className={summary ? "text-muted-foreground" : undefined}>Grok Build plan</span>
      <span className="font-medium tabular-nums">{label}% remaining</span>
    </div>
  );
  if (summary) return balance;
  return (
    <div className="space-y-2">
      {balance}
      <div
        role="meter"
        aria-label="Grok Build plan remaining"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={remaining}
        className="h-1.5 overflow-hidden rounded-full bg-muted"
      >
        <div className="h-full rounded-full bg-primary" style={{ width: `${remaining}%` }} />
      </div>
      <p className="text-xs text-muted-foreground">
        Period ends <time dateTime={planPeriodEnd}>{formatAbsolute(planPeriodEnd)}</time>
      </p>
    </div>
  );
}
