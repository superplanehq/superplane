import {
  CheckCircle2,
  GitMerge,
  GitPullRequest,
  GitPullRequestClosed,
  History,
  MessageSquareText,
  RotateCcw,
  Timer,
  Undo2,
} from "lucide-react";
import { formatCompactDuration } from "@/lib/duration";
import { cn } from "@/lib/utils";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { deliveryMetrics } from "./deliveryMetrics";
import { formatCount, type MetricsReport } from "./metricsReport";

type Delivery = ReturnType<typeof deliveryMetrics>;
const percent = new Intl.NumberFormat("en-US", { style: "percent", maximumFractionDigits: 1 }).format;
const card = cn(factoryCardClassName, "flex min-w-0 flex-col px-5 pt-4 pb-3");
const caption = "mt-auto border-t border-border pt-3 text-xs text-muted-foreground";

function DeliveryQuality({ data }: { data: Delivery }) {
  const { reviewed, accepted, changes, reopened, reverted, merged } = data;
  const rows = [
    {
      label: "First-pass acceptance",
      icon: CheckCircle2,
      value: reviewed ? percent(accepted / reviewed) : "—",
      detail: reviewed ? `${formatCount(accepted)} of ${formatCount(reviewed)} tasks` : "No decisions",
    },
    {
      label: "Changes requested",
      icon: RotateCcw,
      value: reviewed ? formatCount(changes) : "—",
      detail: "At first review",
    },
    { label: "Tasks reopened", icon: History, value: formatCount(reopened), detail: "After completion" },
    {
      label: "PRs reverted",
      icon: Undo2,
      value: merged ? percent(reverted / merged) : "—",
      detail: merged ? `${formatCount(reverted)} of ${formatCount(merged)} merges` : "No merges",
    },
  ];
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
      <p className={caption}>
        First-pass acceptance counts tasks approved at the first review. Reverts use PRs merged in this period through
        the end date.
      </p>
    </section>
  );
}

const prRows = [
  { key: "opened", label: "Opened", icon: GitPullRequest },
  { key: "reviewed", label: "Reviewed by workspace", icon: MessageSquareText },
  { key: "merged", label: "Merged", icon: GitMerge },
  { key: "closed", label: "Closed without merge", icon: GitPullRequestClosed },
  { key: "medianReview", label: "Median time to first review", icon: Timer },
] as const;

function PullRequestDelivery({ data }: { data: Delivery }) {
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
          {prRows.map(({ key, label, icon: Icon }) => (
            <tr key={key}>
              <th scope="row" className="py-1.5 pr-2 text-left font-normal">
                <span className="flex items-center gap-2">
                  <Icon className="size-4 shrink-0 text-muted-foreground" />
                  {label}
                </span>
              </th>
              {(["workspace", "imported"] as const).map((origin) => {
                const value = data[origin][key];
                if (value === null) return <td key={origin}>—</td>;
                return (
                  <td key={origin} className="whitespace-nowrap font-medium">
                    {key === "medianReview" ? formatCompactDuration(value * 60_000) || "<1m" : formatCount(value)}
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
      <p className={caption}>
        PRs are grouped by where they originated. Review time runs from opening to the first human review.
      </p>
    </section>
  );
}

export function VelocityDelivery({ report }: { report: MetricsReport }) {
  const data = deliveryMetrics(report);
  const hasRequests = [data.workspace, data.imported].some(
    (group) => group.opened || group.merged || group.reviewed || group.closed || group.medianReview !== null,
  );
  if (!hasRequests && !data.reviewed && !data.reopened) return null;
  return (
    <div className={cn("grid min-w-0 gap-4", hasRequests && "lg:grid-cols-2")}>
      <DeliveryQuality data={data} />
      {hasRequests && <PullRequestDelivery data={data} />}
    </div>
  );
}
