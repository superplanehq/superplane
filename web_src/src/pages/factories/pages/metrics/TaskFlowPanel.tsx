import { useMemo, useState } from "react";
import { Info } from "lucide-react";
import type { FactoriesFactoryMetricVelocityPeriod } from "@/api-client";
import { Badge } from "@/components/reui/badge";
import { Frame, FrameHeader, FramePanel, FrameFooter } from "@/components/reui/frame";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { ScopePills } from "../../workOrders/header/ScopePills";
import { formatCount, formatRate } from "./metricsReport";
import { buildTaskFlow, flowViews, statuses, type Entry, type FlowView, type Graph } from "./taskFlow";
import { JourneyFlow } from "./TaskJourneyFlow";

type TaskFlowProps = {
  period: FactoriesFactoryMetricVelocityPeriod;
  labelsEnabled: boolean;
};

function FlowHint() {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button type="button" aria-label="About task flow" className="inline-flex cursor-help text-muted-foreground">
          <Info className="size-3.5" />
        </button>
      </TooltipTrigger>
      <TooltipContent className="max-w-64">
        Open tasks and drafts stop in their current column. Averages include visits with known start and end times. Done
        includes completed, rejected and failed tasks.
      </TooltipContent>
    </Tooltip>
  );
}

function FlowSummary({ graph }: { graph: Graph }) {
  const unit = graph.overlappingLabels ? "assignment" : "task";
  return (
    <ul className="sr-only">
      {graph.links.map(
        (link) =>
          graph.nodes[link.source].kind !== "bridge" && (
            <li key={link.source + "-" + link.target}>
              {link.from} to {link.to} · {formatCount(link.value)} {link.value === 1 ? unit : unit + "s"}
            </li>
          ),
      )}
    </ul>
  );
}

function taskCountUnit(count: number, assignments: boolean) {
  if (assignments) return "label assignments";
  return count === 1 ? "task created" : "tasks created";
}

export function TaskFlowPanel({ period, labelsEnabled }: TaskFlowProps) {
  const [selection, setSelection] = useState<FlowView>("Total");
  const [hovered, setHovered] = useState<Entry>();
  const available = flowViews.filter(({ id }) => id !== "Labels" || labelsEnabled);
  const hasTasks = Boolean(period.totals?.createdTasks?.total);
  const group = hasTasks && available.some(({ id }) => id === selection) ? selection : "Total";
  const graph = useMemo(() => buildTaskFlow(period, group), [period, group]);
  if (!graph) return null;

  const entry = graph.nodes.some((node) => node.entry === hovered) ? hovered : undefined;
  const totals = entry?.summary ?? graph.summary;
  const showAssignments = graph.overlappingLabels && !entry;
  const unit = showAssignments ? "label assignment" : "task";
  const visibleStatuses = statuses.filter(({ id }) => id !== "failed" || graph.summary.failed > 0);
  return (
    <Frame dense spacing="default" role="region" aria-label="Task flow" className="@container w-full min-w-0">
      <FrameHeader className="min-w-0 flex-row flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 items-center gap-2 @max-xl:w-full @xl:max-w-[calc(100%-18rem)]">
          <h2 className="shrink-0 text-sm font-semibold">Task flow</h2>
          <Badge variant="outline" className="min-w-0 shrink tabular-nums">
            {entry && <span className="truncate">{entry.name} · </span>}
            <span className="shrink-0">
              {formatCount(totals.total)} {taskCountUnit(totals.total, showAssignments)}
            </span>
          </Badge>
          <FlowHint />
        </div>
        {hasTasks && (
          <div className="ml-auto max-w-full overflow-x-auto">
            <ScopePills value={group} options={available} onChange={setSelection} testIdPrefix="sankey-group" />
          </div>
        )}
      </FrameHeader>
      <FramePanel>
        <JourneyFlow key={group} graph={graph} entry={entry} onEntry={setHovered} />
        <FlowSummary graph={graph} />
      </FramePanel>
      {hasTasks && (
        <FrameFooter className="flex-row flex-wrap items-center justify-start gap-x-6 gap-y-1 text-xs tabular-nums">
          {visibleStatuses.map(({ id, name, color }) => (
            <span key={id} className="inline-flex items-center gap-1.5 text-muted-foreground">
              <span className={cn("size-2 rounded-xs", color)} />
              {name}
              <strong className="font-medium text-foreground">{formatCount(totals[id])}</strong>(
              {formatRate(totals[id] / totals.total)})
            </span>
          ))}
          {totals.paths < totals.total && (
            <p className="w-full text-muted-foreground">
              Paths shown for {formatCount(totals.paths)} of {formatCount(totals.total)} {unit}
              {totals.total === 1 ? "" : "s"}.
            </p>
          )}
          {graph.overlappingLabels && (
            <p className="w-full text-muted-foreground">Tasks with multiple labels appear once for each label.</p>
          )}
        </FrameFooter>
      )}
    </Frame>
  );
}
