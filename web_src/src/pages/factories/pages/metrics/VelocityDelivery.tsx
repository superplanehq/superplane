import {
  CheckCircle2,
  CircleAlert,
  type LucideIcon,
  GitMerge,
  GitPullRequest,
  GitPullRequestClosed,
  History,
  RotateCcw,
} from "lucide-react";
import type { FactoriesFactoryMetricVelocityPeriod, FactoriesFactoryMetricVelocityPrs } from "@/api-client";
import { cn } from "@/lib/utils";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { formatCount, formatRate } from "./metricsReport";
import { deliveryCount, velocityTotals } from "./velocityReport";

const card = cn(factoryCardClassName, "flex min-w-0 flex-col px-5 pt-4 pb-3");

type QualityRow = { label: string; icon: LucideIcon; value: string; detail: string };

function DeliveryQuality({ rows }: { rows: QualityRow[] }) {
  return (
    <section className={card}>
      <h2 className="text-sm font-semibold">Delivery quality</h2>
      <dl className="my-2 grid flex-1 divide-y divide-border/60">
        {rows.map(({ label, icon: Icon, value, detail }) => (
          <div key={label} className="flex items-center justify-between gap-2 py-2 text-[13px]">
            <dt className="flex items-center gap-2">
              <Icon className="size-4 shrink-0 text-muted-foreground" />
              {label}
            </dt>
            <dd className="flex flex-wrap items-center justify-end gap-x-3 text-right tabular-nums">
              <span className="text-xs text-muted-foreground">{detail}</span>
              <span className="min-w-12 font-medium">{value}</span>
            </dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

type PullRequestRow = { label: string; icon: LucideIcon; workspace: string; imported: string };

function PullRequestDelivery({ rows }: { rows: PullRequestRow[] }) {
  return (
    <section className={card}>
      <h2 className="text-sm font-semibold">Pull request delivery</h2>
      <table aria-label="Pull request delivery" className="my-2 w-full text-right text-[13px] tabular-nums">
        <thead className="border-b border-border text-xs text-muted-foreground">
          <tr className="[&>th]:py-2 [&>th]:font-medium">
            <th scope="col" className="text-left">
              Activity
            </th>
            <th scope="col">Workspace</th>
            <th scope="col" className="pl-2">
              Imported
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map(({ label, icon: Icon, workspace, imported }) => (
            <tr key={label}>
              <th scope="row" className="py-1.5 pr-2 text-left font-normal">
                <span className="flex items-center gap-2">
                  <Icon className="size-4 shrink-0 text-muted-foreground" />
                  {label}
                </span>
              </th>
              <td className="whitespace-nowrap font-medium">{workspace}</td>
              <td className="whitespace-nowrap font-medium">{imported}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

const trackedRows = [
  { key: "linked", label: "Linked", icon: GitPullRequest },
  { key: "merged", label: "Merged", icon: GitMerge },
  { key: "closedUnmerged", label: "Closed without merge", icon: GitPullRequestClosed },
] as const;

function hasActivity(group?: FactoriesFactoryMetricVelocityPrs) {
  return Boolean(group?.linked || group?.merged || group?.closedUnmerged);
}

function TrackedPullRequests({ current }: { current: FactoriesFactoryMetricVelocityPeriod }) {
  if (!hasActivity(current.workspace) && !hasActivity(current.imported)) {
    return (
      <section className={card}>
        <h2 className="text-sm font-semibold">Pull request delivery</h2>
        <p className="my-auto py-8 text-sm text-muted-foreground">
          No pull requests were linked, merged, or closed in this period. Try another date range.
        </p>
      </section>
    );
  }
  const rows = trackedRows.map(({ key, label, icon }) => ({
    label,
    icon,
    workspace: formatCount(current.workspace?.[key] ?? 0),
    imported: formatCount(current.imported?.[key] ?? 0),
  }));
  return <PullRequestDelivery rows={rows} />;
}

export function VelocityDelivery({ current }: { current: FactoriesFactoryMetricVelocityPeriod }) {
  const totals = velocityTotals(current.totals);
  const { completed, failedTasks, rejectedAfterStart } = totals;
  const closed = deliveryCount(totals);
  const reopened = current.totals?.reopened ?? 0;
  const rows = [
    {
      label: "Completion rate",
      icon: CheckCircle2,
      value: closed ? formatRate(completed / closed) : "—",
      detail: closed
        ? `${formatCount(completed)} of ${formatCount(closed)} ${closed === 1 ? "task" : "tasks"}`
        : "No eligible tasks",
    },
    { label: "Tasks reopened", icon: History, value: formatCount(reopened), detail: "After completion" },
    { label: "Tasks rejected", icon: RotateCcw, value: formatCount(rejectedAfterStart), detail: "After start" },
    { label: "Failed tasks", icon: CircleAlert, value: formatCount(failedTasks), detail: "At closure" },
  ];
  return (
    <div className="grid min-w-0 gap-4 lg:grid-cols-2">
      <DeliveryQuality rows={rows} />
      <TrackedPullRequests current={current} />
    </div>
  );
}
