import { useState } from "react";
import { formatCompactDuration } from "@/lib/duration";
import { cn } from "@/lib/utils";
import { ScopePills } from "../../workOrders/header/ScopePills";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { MetricsOwnerAvatar } from "./MetricsOwnerAvatar";
import { elapsedMinutes, formatCount, formatRate, median, type MetricsReport, type MetricsTask } from "./metricsReport";
import { groupsFor, type TaskGroup } from "./spendRanks";

const options = [
  { id: "Sources", label: "Sources", tooltip: "Group tasks by source" },
  { id: "Labels", label: "Labels", tooltip: "Group tasks by label" },
  { id: "People", label: "People", tooltip: "Group tasks by owner" },
] as const;

const dimensions = { Sources: "Source", Labels: "Label", People: "Person" };

type Row = {
  id: string;
  name: string;
  owner: MetricsTask["owner"];
  started: number;
  completed: number;
  rejected: number;
  failedTasks: number;
  minutes: number[];
};

function breakdown(report: MetricsReport, group: TaskGroup) {
  const rows = new Map<string, Row>();
  let overlap = false;
  for (const event of ["started", "completed", "rejected", "failedTasks"] as const) {
    for (const task of report[event]) {
      const groups = groupsFor(task, group);
      if (groups.length > 1) overlap = true;
      const minutes = event === "completed" ? elapsedMinutes(task) : null;
      for (const item of groups) {
        const row: Row = rows.get(item.id) ?? {
          ...item,
          owner: task.owner,
          started: 0,
          completed: 0,
          rejected: 0,
          failedTasks: 0,
          minutes: [],
        };
        row[event]++;
        if (minutes !== null) row.minutes.push(minutes);
        rows.set(item.id, row);
      }
    }
  }
  const sorted = [...rows.values()].sort(
    (a, b) => b.completed - a.completed || b.started - a.started || a.name.localeCompare(b.name),
  );
  return { rows: sorted, overlap };
}

function cycleTime(values: number[]) {
  const minutes = median(values);
  if (minutes === null) return "—";
  return formatCompactDuration(minutes * 60_000) || "<1m";
}

function CompletionRate({ row }: { row: Row }) {
  const closed = row.completed + row.rejected + row.failedTasks;
  if (!closed) return "—";
  return (
    <span className="flex items-center justify-end gap-2">
      <span aria-hidden className="hidden h-1.5 w-20 overflow-hidden rounded-full lg:flex">
        <span className="bg-emerald-500" style={{ flexGrow: row.completed }} />
        <span className="bg-amber-500" style={{ flexGrow: row.rejected }} />
        <span className="bg-rose-400" style={{ flexGrow: row.failedTasks }} />
      </span>
      <span className="lg:w-14">{formatRate(row.completed / closed)}</span>
    </span>
  );
}

export function VelocityBreakdown({ report, labelsEnabled }: { report: MetricsReport; labelsEnabled: boolean }) {
  const [selection, setSelection] = useState<TaskGroup>("Sources");
  const available = options.filter((option) => option.id !== "Labels" || labelsEnabled);
  const group = selection === "Labels" && !labelsEnabled ? "Sources" : selection;
  const { rows, overlap } = breakdown(report, group);
  const dimension = dimensions[group];
  return (
    <section className={cn(factoryCardClassName, "min-w-0 pb-2")}>
      <div className="flex flex-wrap items-center justify-between gap-2 px-5 pt-4 pb-2">
        <h2 className="text-sm font-semibold">Velocity breakdown</h2>
        <ScopePills value={group} onChange={setSelection} options={available} testIdPrefix="metrics-velocity" />
      </div>
      {rows.length === 0 ? (
        <p className="px-5 py-6 text-sm text-muted-foreground">No tasks started or closed in this period.</p>
      ) : (
        <div className="overflow-x-auto">
          <table
            className="w-full text-right text-[13px] tabular-nums"
            aria-label={`Velocity by ${dimension.toLowerCase()}`}
          >
            <thead className="border-b border-border text-xs whitespace-nowrap text-muted-foreground">
              <tr className="[&>th]:px-3 [&>th]:py-2 [&>th]:font-medium">
                <th scope="col" className="sticky left-0 bg-card text-left first:pl-5">
                  {dimension}
                </th>
                <th scope="col">Started</th>
                <th scope="col" aria-sort="descending">
                  Completed
                </th>
                <th scope="col">Rejected</th>
                <th scope="col">Failed</th>
                <th scope="col">Completion rate</th>
                <th scope="col" className="last:pr-5">
                  Median cycle time
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border/70">
              {rows.map((row) => (
                <tr key={row.id} className="[&>td]:px-3 [&>td]:py-3">
                  <th
                    scope="row"
                    className="sticky left-0 min-w-32 bg-card py-3 pr-3 pl-5 text-left font-medium md:w-1/3"
                  >
                    <span className="flex max-w-32 items-center gap-2 wrap-anywhere md:max-w-none">
                      {group === "People" && <MetricsOwnerAvatar owner={row.owner} />}
                      {row.name}
                    </span>
                  </th>
                  <td>{formatCount(row.started)}</td>
                  <td className="font-medium">{formatCount(row.completed)}</td>
                  <td>{formatCount(row.rejected)}</td>
                  <td>{formatCount(row.failedTasks)}</td>
                  <td>
                    <CompletionRate row={row} />
                  </td>
                  <td className="whitespace-nowrap last:pr-5">{cycleTime(row.minutes)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {overlap && (
        <p className="px-5 pt-1 pb-2 text-xs text-muted-foreground">
          A task with multiple labels counts once under each label.
        </p>
      )}
    </section>
  );
}
