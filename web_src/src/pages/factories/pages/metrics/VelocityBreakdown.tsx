import { useState } from "react";
import { cn } from "@/lib/utils";
import { ScopePills } from "../../workOrders/header/ScopePills";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { MetricsOwnerAvatar } from "./MetricsOwnerAvatar";
import { dateLabel, formatCount, formatRate } from "./metricsReport";
import type { TaskGroup } from "./spendRanks";
import { completionSummary, type TaskOutcomes, type VelocityReport } from "./velocityReport";

const options = [
  { id: "Sources", label: "Sources", tooltip: "Group tasks by source" },
  { id: "Labels", label: "Labels", tooltip: "Group tasks by label" },
  { id: "People", label: "People", tooltip: "Group tasks by owner" },
] as const;

const dimensions = { Sources: "Source", Labels: "Label", People: "Person" };
const outcomes = [
  { key: "completed", label: "Completed", color: "bg-emerald-500" },
  { key: "open", label: "Open", color: "bg-sky-400" },
  { key: "draft", label: "Draft", color: "bg-indigo-400" },
  { key: "prClosed", label: "PR closed", color: "bg-amber-500" },
  { key: "rejected", label: "Rejected", color: "bg-rose-400" },
  { key: "failed", label: "Failed", color: "bg-red-600" },
  { key: "archived", label: "Archived", color: "bg-slate-400" },
] as const;

type OutcomeColumn = (typeof outcomes)[number];

function OutcomeCells({ counts, columns }: { counts: TaskOutcomes; columns: OutcomeColumn[] }) {
  return (
    <>
      <td className="px-3 font-semibold">{formatCount(counts.total)}</td>
      {columns.map(({ key }) => (
        <td key={key} className={cn("px-3", !counts[key] && "text-muted-foreground/60")}>
          {formatCount(counts[key])}
        </td>
      ))}
      <td className="w-[18%] pr-5 pl-3">
        <div className="flex items-center justify-end gap-2">
          <div className="flex h-2 min-w-20 flex-1 overflow-hidden rounded-full" aria-hidden>
            {columns.map(({ key, color, label }) => (
              <div
                key={key}
                title={`${label} · ${formatCount(counts[key])}`}
                className={color}
                style={{ flexGrow: counts[key] }}
              />
            ))}
          </div>
          <span className="w-14 font-medium" title={completionSummary(counts)}>
            {counts.completionRate === null ? "—" : formatRate(counts.completionRate)}
          </span>
        </div>
      </td>
    </>
  );
}

export function VelocityBreakdown({ report, labelsEnabled }: { report: VelocityReport; labelsEnabled: boolean }) {
  const [selection, setSelection] = useState<TaskGroup>("Sources");
  const available = options.filter((option) => option.id !== "Labels" || labelsEnabled);
  const group = selection === "Labels" && !labelsEnabled ? "Sources" : selection;
  const { rows, overlap } = report.breakdown(group);
  const columns = outcomes.filter(({ key }) => key !== "failed" || report.outcomes.failed > 0);
  const dimension = dimensions[group];
  return (
    <section className={cn(factoryCardClassName, "min-w-0 overflow-hidden")}>
      <div className="flex flex-wrap items-center justify-between gap-3 px-5 pt-4 pb-3">
        <div>
          <h2 className="text-sm font-semibold">Tasks created in this period</h2>
          {report.asOf && (
            <p className="mt-1 text-xs text-muted-foreground">Status as of {dateLabel(report.asOf, true)}</p>
          )}
        </div>
        <ScopePills value={group} onChange={setSelection} options={available} testIdPrefix="metrics-velocity" />
      </div>
      {rows.length === 0 ? (
        <p className="border-t py-8 text-center text-sm text-muted-foreground">No tasks created in this period.</p>
      ) : (
        <div className="overflow-x-auto">
          <table
            className="w-full min-w-[920px] text-right text-[13px] whitespace-nowrap tabular-nums"
            aria-label={`Velocity by ${dimension.toLowerCase()}`}
          >
            <thead className="text-xs text-muted-foreground">
              <tr className="[&>th]:px-3 [&>th]:py-2.5 [&>th]:font-medium">
                <th scope="col" className="sticky left-0 bg-card text-left first:pl-5">
                  {dimension}
                </th>
                <th scope="col" aria-sort="descending">
                  Created
                </th>
                {columns.map(({ key, color, label }) => (
                  <th
                    scope="col"
                    key={key}
                    title={key === "prClosed" ? "The linked PR closed without a merge." : undefined}
                  >
                    <span className={cn("mr-1.5 inline-block size-2 rounded-xs", color)} />
                    {label}
                  </th>
                ))}
                <th
                  scope="col"
                  className="last:pr-5"
                  title="Completed tasks divided by all tasks created in this period"
                >
                  Completion rate
                </th>
              </tr>
            </thead>
            <tbody className="[&_tr]:border-t [&_tr]:border-border">
              {rows.map((row) => (
                <tr key={row.id} className="hover:bg-muted/30">
                  <th scope="row" className="sticky left-0 bg-card py-2.5 pr-3 pl-5 text-left font-medium">
                    <span className="flex max-w-32 items-center gap-2 wrap-anywhere whitespace-normal md:max-w-60">
                      {group === "People" && <MetricsOwnerAvatar owner={row.id === "unassigned" ? undefined : row} />}
                      {row.name}
                    </span>
                  </th>
                  <OutcomeCells counts={row.outcomes} columns={columns} />
                </tr>
              ))}
            </tbody>
            <tfoot className="border-t bg-muted/25 font-semibold">
              <tr>
                <th scope="row" className="sticky left-0 bg-card py-3 pl-5 text-left">
                  Total
                </th>
                <OutcomeCells counts={report.outcomes} columns={columns} />
              </tr>
            </tfoot>
          </table>
        </div>
      )}
      {overlap && (
        <p className="px-5 py-2 text-xs text-muted-foreground">
          A task with multiple labels counts once under each label.
        </p>
      )}
    </section>
  );
}
