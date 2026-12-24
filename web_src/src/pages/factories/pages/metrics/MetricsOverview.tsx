import { useState } from "react";
import { Bug, CheckCircle2, CodeXml, GitMerge, ShieldCheck } from "lucide-react";
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts";
import { ChartContainer, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart";
import { Button } from "@/components/ui/button";
import { formatCompactDuration } from "@/lib/duration";
import { cn } from "@/lib/utils";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { Change } from "./Change";
import { deliveryMetrics } from "./deliveryMetrics";
import {
  dateLabel,
  formatCount,
  formatRate,
  formatSpend,
  type MetricsReport,
  type WorkspaceOutcome,
} from "./metricsReport";

type Props = { report: MetricsReport; previous?: MetricsReport };

function Heading({ children }: { children: string }) {
  return (
    <div className="flex items-center gap-3">
      <h2 className="text-[13px] font-medium">{children}</h2>
      <span aria-hidden className="h-px flex-1 bg-border" />
    </div>
  );
}

function SummaryTile({
  name,
  value,
  display,
  detail,
  previous,
  better,
}: {
  name: string;
  value: number | null;
  display?: string;
  detail: string;
  previous?: number | null;
  better?: "up" | "down";
}) {
  return (
    <article aria-label={name} className={cn(factoryCardClassName, "flex min-w-0 flex-col gap-2 p-4")}>
      <span className="text-[13px] text-muted-foreground">{name}</span>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <strong className="text-2xl font-semibold tracking-tight tabular-nums sm:text-[28px]">
          {display ?? (value === null ? "—" : formatCount(value))}
        </strong>
        {value !== null && !!previous && (
          <span className="inline-flex rounded-sm bg-muted px-1.5 py-0.5 text-xs tabular-nums">
            <Change value={value} previous={previous} better={better} />
          </span>
        )}
      </div>
      <span className="mt-auto text-xs text-muted-foreground">{detail}</span>
    </article>
  );
}

function OverviewTotals({ report, previous }: Props) {
  const data = deliveryMetrics(report);
  const before = previous && deliveryMetrics(previous);
  const showPRs = report.pullRequests?.some((pr) => pr.origin === "workspace");
  const closed = report.completed.length + report.rejected.length + report.failedTasks.length;
  const completed = (
    <SummaryTile
      name="Tasks completed"
      value={report.completed.length}
      previous={previous?.completed.length}
      better="up"
      detail={
        closed
          ? `${formatRate(report.completed.length / closed)} of ${formatCount(closed)} closed tasks`
          : "No closed tasks"
      }
    />
  );
  return (
    <div className="grid grid-cols-2 gap-3 lg:grid-cols-4 lg:gap-4">
      {report.runsOnly ? (
        <>
          <SummaryTile
            name="Successful runs"
            value={report.runs.length - report.failed.length}
            previous={previous && previous.runs.length - previous.failed.length}
            better="up"
            detail={`${formatRate(report.successRate!)} of finished runs`}
          />
          <SummaryTile
            name="Finished runs"
            value={report.runs.length}
            previous={previous?.runs.length}
            detail={`${formatCount(report.automations.length)} active automations`}
          />
          <SummaryTile
            name="Failed runs"
            value={report.failed.length}
            previous={previous?.failed.length}
            better="down"
            detail={`${formatSpend(report.failedSpend)} spent on failures`}
          />
        </>
      ) : (
        <>
          {showPRs && (
            <SummaryTile
              name="PRs merged"
              value={data.workspace.merged}
              previous={before?.workspace.merged}
              better="up"
              detail="Opened by SuperPlane"
            />
          )}
          {completed}
          {!showPRs && (
            <SummaryTile
              name="Tasks started"
              value={report.started.length}
              previous={previous?.started.length}
              detail={`${formatCount(report.open.length)} open at period end`}
            />
          )}
          <SummaryTile
            name="Median cycle time"
            value={report.medianMinutes}
            previous={previous?.medianMinutes}
            better="down"
            display={
              report.medianMinutes === null ? "—" : formatCompactDuration(report.medianMinutes * 60_000) || "<1m"
            }
            detail={`Across ${formatCount(report.timedCount)} completed ${report.timedCount === 1 ? "task" : "tasks"}`}
          />
        </>
      )}
      <SummaryTile
        name="Recorded spend"
        value={report.spend}
        previous={previous?.spend}
        display={formatSpend(report.spend)}
        detail={
          report.taskCosts.average === null
            ? "Models and sandboxes"
            : `${formatSpend(report.taskCosts.average)} average per task`
        }
      />
    </div>
  );
}

const appearance = {
  bug: { Icon: Bug, color: "var(--color-violet-400)", tone: "bg-violet-500/15 text-violet-600 dark:text-violet-300" },
  shield: {
    Icon: ShieldCheck,
    color: "var(--color-teal-500)",
    tone: "bg-teal-500/15 text-teal-700 dark:text-teal-300",
  },
  code: { Icon: CodeXml, color: "var(--color-blue-400)", tone: "bg-blue-500/15 text-blue-600 dark:text-blue-300" },
  result: {
    Icon: CheckCircle2,
    color: "var(--color-emerald-500)",
    tone: "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300",
  },
};

function OutcomeCard({ outcome, report, previous }: Props & { outcome: WorkspaceOutcome }) {
  const { Icon, color, tone } = appearance[outcome.icon ?? "result"];
  const { name, records } = outcome;
  const earlier = previous?.outcomes?.find((item) => item.name === name);
  const daily = report.days.map(({ date }) => ({
    date,
    count: records.filter((record) => record.at.startsWith(date)).length,
  }));
  const byTask = new Map<string, typeof records>();
  for (const record of records) {
    const group = byTask.get(record.taskId) ?? [];
    group.push(record);
    byTask.set(record.taskId, group);
  }
  const [expanded, setExpanded] = useState(false);
  const results = [...byTask];
  const single = report.outcomes?.length === 1;
  const limit = single ? 4 : 2;
  const visible = expanded ? results : results.slice(0, limit);
  return (
    <article
      aria-label={name}
      className={cn(factoryCardClassName, "flex min-w-0 flex-col overflow-hidden", single && "lg:flex-row")}
    >
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2 px-4 pt-4">
          <span className={cn("flex size-6 shrink-0 items-center justify-center rounded", tone)}>
            <Icon className="size-4" aria-hidden />
          </span>
          <h3 className="text-sm font-medium">{name}</h3>
        </div>
        <div className="mt-2 flex flex-wrap items-center gap-3 px-4">
          <strong className="text-[28px] leading-tight font-semibold tracking-tight tabular-nums">
            {formatCount(records.length)}
          </strong>
          {!!earlier?.records.length && (
            <span className="text-xs">
              <Change value={records.length} previous={earlier.records.length} better="up" />
            </span>
          )}
        </div>
        <p className="mt-1 min-h-9 px-4 text-xs leading-[18px] text-muted-foreground">{outcome.description}</p>
        <div className="my-4 px-4">
          <ChartContainer config={{ count: { label: name, color } }} className="h-[148px] w-full aspect-auto">
            <BarChart data={daily} margin={{ top: 6, left: 0, bottom: 0, right: 6 }} barCategoryGap="20%">
              <CartesianGrid vertical={false} stroke="var(--border)" />
              <XAxis
                dataKey="date"
                tickFormatter={(day) => dateLabel(day)}
                tickLine={false}
                axisLine={false}
                tickMargin={8}
                minTickGap={20}
                height={26}
                interval="preserveStartEnd"
              />
              <YAxis
                tickLine={false}
                axisLine={false}
                tickCount={4}
                allowDecimals={false}
                width="auto"
                tickFormatter={formatCount}
              />
              <ChartTooltip
                cursor={{ fill: "var(--muted)", fillOpacity: 0.5 }}
                content={<ChartTooltipContent labelFormatter={(day) => dateLabel(String(day), true)} />}
              />
              <Bar dataKey="count" fill={color} maxBarSize={36} radius={[2, 2, 0, 0]} isAnimationActive={false} />
            </BarChart>
          </ChartContainer>
        </div>
      </div>
      <div
        className={cn(
          "border-t border-border bg-muted/20 px-4 pt-3 pb-4",
          single && "min-w-0 lg:w-[46%] lg:border-t-0 lg:border-l",
        )}
      >
        <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
          <span>Related tasks</span>
          {results.length > limit && (
            <Button
              variant="link"
              size="xs"
              className="h-5 px-0 text-xs text-muted-foreground"
              aria-expanded={expanded}
              onClick={() => setExpanded(!expanded)}
            >
              {expanded ? "Show less" : `View all ${formatCount(results.length)} tasks`}
            </Button>
          )}
        </div>
        {results.length === 0 && (
          <p className="mt-3 text-[13px] text-muted-foreground">No confirmed results in this period.</p>
        )}
        <ul className={cn("mt-2 space-y-3", expanded && "max-h-72 overflow-y-auto")}>
          {visible.map(([id, confirmations]) => {
            const task = report.byId.get(id)!;
            const latest = confirmations[0];
            return (
              <li key={id} className="flex items-start gap-2 text-[13px]">
                {task.evidence?.startsWith("PR #") ? (
                  <GitMerge className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />
                ) : (
                  <CheckCircle2 className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />
                )}
                <div className="min-w-0">
                  <div className={cn(!expanded && "truncate")} title={task.title}>
                    {task.title}
                  </div>
                  <div className="mt-0.5 text-xs text-muted-foreground">
                    {confirmations.length > 1
                      ? `${formatCount(confirmations.length)} findings cleared`
                      : latest.evidence}{" "}
                    · {dateLabel(latest.at)}
                    {expanded && (
                      <div>
                        {task.id} · {task.evidence ?? "Task recorded"}
                      </div>
                    )}
                  </div>
                </div>
              </li>
            );
          })}
        </ul>
      </div>
    </article>
  );
}

export function MetricsOverview({ report, previous }: Props) {
  return (
    <>
      <Heading>Workspace summary</Heading>
      <OverviewTotals report={report} previous={previous} />
      {!report.runsOnly && !!report.outcomes?.length && (
        <>
          <Heading>Impact</Heading>
          <div
            className={cn(
              "grid min-w-0 gap-4",
              report.outcomes.length === 2 && "lg:grid-cols-2",
              report.outcomes.length > 2 && "lg:grid-cols-3",
            )}
          >
            {report.outcomes.map((outcome) => (
              <OutcomeCard key={outcome.name} outcome={outcome} report={report} previous={previous} />
            ))}
          </div>
        </>
      )}
    </>
  );
}
