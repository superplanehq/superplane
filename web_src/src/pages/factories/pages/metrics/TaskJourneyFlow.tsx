import { useEffect, useRef, useState, type CSSProperties } from "react";
import { ArrowRight } from "lucide-react";
import { Sankey, type SankeyLinkProps, type SankeyNode, type SankeyNodeProps } from "recharts";
import { ChartContainer, ChartTooltip, ChartTooltipContent, type ChartConfig } from "@/components/ui/chart";
import { cn } from "@/lib/utils";
import { formatRate, formatCount } from "./metricsReport";
import {
  averageDuration,
  type FlowNode,
  type FlowLink,
  type Graph,
  type Entry,
  type Focus,
  focusFor,
  type ColumnHeader,
  headingFor,
  lineageOf,
} from "./taskFlow";

// ReUI Chart 49, adapted for task flow.
/** A 12% feathered edge on a mask three times the chart's width, so it always
 * covers the left edge and the labels there never blink at the end. */
const SWEEP_MASK = "linear-gradient(to right, #000 48%, transparent 52%)";

// CSS-only motion: one keyframe-only feathered mask sweeps the flow in on a
// single curve, while pulses ride each link at a density set by volume.
const MOTION_STYLE = `
@keyframes task-flow-sweep {
  from { mask-image: ${SWEEP_MASK}; mask-size: 300% 100%; mask-repeat: no-repeat; mask-position: 78% 0; }
  to { mask-image: ${SWEEP_MASK}; mask-size: 300% 100%; mask-repeat: no-repeat; mask-position: 22% 0; }
}
@keyframes task-flow-appear { from { opacity: 0; } }
@keyframes task-flow-pulse {
  0% { offset-distance: 0%; opacity: 0; }
  12%, 88% { opacity: 1; }
  100% { offset-distance: 100%; opacity: 0; }
}
@keyframes task-flow-leak {
  0% { offset-distance: 0%; opacity: 0; }
  14% { opacity: 1; }
  100% { offset-distance: 64%; opacity: 0; }
}
.task-flow-sweep { animation: task-flow-sweep 1400ms cubic-bezier(0.3, 0, 0.2, 1) backwards; }
.task-flow-pulses { animation: task-flow-appear 600ms ease-out backwards; }
.task-flow-pulse { offset-rotate: 0deg; animation: task-flow-pulse var(--task-flow-dur) linear var(--task-flow-delay) infinite; }
.task-flow-pulse[data-leak] { animation-name: task-flow-leak; }
[data-task-flow-paused] .task-flow-pulse { animation-play-state: paused; }
@media (prefers-reduced-motion: reduce) {
  .task-flow-sweep, .task-flow-pulses { animation: none; }
  .task-flow-pulse { display: none; }
}
`;

type Hover = { type: "node" | "link"; index: number } | null;

type LaidOutNode = SankeyNode & FlowNode;

const CHART_CONFIG = {
  journey: { label: "Task flow", color: "var(--foreground)" },
  completed: { label: "Completed", color: "var(--success)" },
  rejected: { label: "Rejected", color: "var(--destructive)" },
  failed: { label: "Failed", color: "var(--color-red-600)" },
  archived: { label: "Archived", color: "var(--color-slate-400)" },
} satisfies ChartConfig;

const NODE_WIDTH = 4;
const COLUMN_WIDTH = 136;
const MARGIN = { top: 80, right: COLUMN_WIDTH, bottom: 16, left: 144 };
const TOTAL_MARGIN = { ...MARGIN, left: 2 };
const LABEL_GAP = 10;
const NODE_PADDING = 26;
/** Pulses per link at full volume; a link's share sets its own count. */
const PULSE_DENSITY = 12;
/** Detuned loop lengths in seconds, so pulses never march in step. */
const PULSE_SECONDS = [4.3, 5.1, 3.9, 4.7, 5.6, 4.1];

/** Link opacity by emphasis: traced, resting, pushed back. */
const LINK_OPACITY = { on: 0.28, rest: 0.12, off: 0.04 };

function ribbonOpacity(active: boolean | undefined) {
  if (active === undefined) return LINK_OPACITY.rest;
  return active ? LINK_OPACITY.on : LINK_OPACITY.off;
}

function emphasisOf(hover: Hover, links: FlowLink[]) {
  if (!hover) return null;
  const trace =
    hover.type === "link"
      ? { up: links[hover.index].source, down: links[hover.index].target }
      : { up: hover.index, down: hover.index };
  const { up, down } = lineageOf(trace.up, trace.down, links);
  return {
    node: (index: number) => up.has(index) || down.has(index),
    link: (link: FlowLink) =>
      (up.has(link.source) && up.has(link.target)) ||
      (down.has(link.source) && down.has(link.target)) ||
      (link.source === trace.up && link.target === trace.down),
  };
}

function Readout({ label, value }: { label: string; value: string }) {
  return (
    <span className="text-muted-foreground flex items-center justify-between gap-4">
      {label}
      <span className="text-foreground font-mono font-medium tabular-nums">{value}</span>
    </span>
  );
}

function Header({ header, end, assignments }: { header: ColumnHeader; end: boolean; assignments: boolean }) {
  const unit = assignments ? "assignment" : "task";
  const sample = header.timedTasks
    ? `Average based on ${formatCount(header.timedTasks)} ${unit}${header.timedTasks === 1 ? "" : "s"}`
    : undefined;
  return (
    <div
      className={cn("text-xs tabular-nums", end && "text-right")}
      style={{ width: COLUMN_WIDTH, marginLeft: end ? NODE_WIDTH - COLUMN_WIDTH : 0 }}
    >
      <div className={cn("flex gap-1 text-muted-foreground", end && "justify-end")}>
        <span className="truncate" title={header.title}>
          {header.title}
        </span>
        {header.count !== undefined && <span className="shrink-0">· {formatCount(header.count)}</span>}
      </div>
      <div className="mt-1" title={sample}>
        <span className={cn("font-semibold", header.focal ? "text-base text-success" : "text-sm text-foreground")}>
          {header.value}
        </span>
        {header.note && <span className="ml-1.5 text-muted-foreground">{header.note}</span>}
      </div>
      {!!header.open && <span className="text-sky-600 dark:text-sky-400">{formatCount(header.open)} open</span>}
      {!!header.draft && (
        <span className="text-indigo-600 dark:text-indigo-400">
          {!!header.open && " · "}
          {formatCount(header.draft)} {header.draft === 1 ? "draft" : "drafts"}
        </span>
      )}
    </div>
  );
}

function readoutDetails(hover: NonNullable<Hover>, graph: Graph) {
  if (hover.type === "link") {
    const { stats, from, to, originCount, timedIn } = graph.links[hover.index];
    return { stats, from, to, origin: originCount, location: timedIn };
  }
  const node = graph.nodes[hover.index];
  return {
    stats: node.stats,
    to: node.name,
    origin: graph.summary.total,
    location: node.kind === "column" ? node.name : node.archivedFrom,
    visit: node.kind === "column" ? node : undefined,
  };
}

function FlowReadout({ hover, graph }: { hover: NonNullable<Hover>; graph: Graph }) {
  const { stats, from, to, origin, location, visit } = readoutDetails(hover, graph);
  const unit = graph.overlappingLabels ? "assignments" : "tasks";
  return (
    <div className="flex max-w-72 flex-1 flex-col gap-1.5 wrap-anywhere">
      <span className="flex items-center gap-1.5 font-medium">
        {from && (
          <>
            {from}
            <ArrowRight className="size-3.5 shrink-0 text-muted-foreground" />
          </>
        )}
        {to}
      </span>
      <Readout label={graph.overlappingLabels ? "Label assignments" : "Tasks"} value={formatCount(stats.tasks)} />
      {stats.tasks < origin && (
        <Readout label={from ? "Share of " + from : "Share of all " + unit} value={formatRate(stats.tasks / origin)} />
      )}
      {location && (
        <>
          <Readout label={"Average time in " + location} value={averageDuration(stats)} />
          <Readout
            label={graph.overlappingLabels ? "Assignments in the average" : "Tasks in the average"}
            value={formatCount(stats.timed)}
          />
        </>
      )}
      {!!visit?.open && <Readout label="Still open here" value={formatCount(visit.open)} />}
      {!!visit?.draft && <Readout label="Drafts here" value={formatCount(visit.draft)} />}
    </div>
  );
}

function nodeLabel(
  { x, y, width, height, index, payload }: SankeyNodeProps,
  total: number,
  lit?: boolean,
  focus?: Focus,
) {
  const node = payload as LaidOutNode;
  if (!node.entry && node.kind !== "outcome") return null;
  let amount = node.stats.tasks;
  if (focus && node.stage !== "journey") {
    // Archive nodes count exits from a specific column. Other outcomes cover the entire group.
    amount = node.stage === "archived" ? focus.nodes[index] : focus.entry.summary[node.stage];
  }
  const labelX = node.entry ? x - MARGIN.left : x + width + LABEL_GAP;
  const labelWidth = (node.entry ? MARGIN.left : MARGIN.right) - LABEL_GAP;
  return (
    <foreignObject x={labelX} y={y + height / 2 - 16} width={labelWidth} height={32} className="pointer-events-none">
      <div className={cn("text-xs", node.entry && "text-right", node.entry && lit === false && "opacity-40")}>
        <div className="truncate font-medium text-foreground">{node.name}</div>
        <div className="truncate text-muted-foreground tabular-nums">
          {formatCount(amount)}
          {!node.entry &&
            (node.archivedFrom
              ? " · " + node.archivedFrom
              : " " + formatRate(amount / (focus?.entry.summary.total ?? total)))}
        </div>
      </div>
    </foreignObject>
  );
}

// Recharts spreads its last activity across all available space. Reserve
// the same width for every board column, even after the final active one.
function flowLayout(graph: Graph) {
  const margin = graph.headers[0].entry ? MARGIN : TOTAL_MARGIN;
  const steps = Math.max(graph.headers.length - 1, graph.lastActiveDepth, 1);
  const fixed = margin.left + NODE_WIDTH + margin.right;
  const minWidth = fixed + steps * (COLUMN_WIDTH + LABEL_GAP);
  const share = graph.lastActiveDepth / steps;
  const width = `calc(${100 * share}% + ${fixed * (1 - share)}px)`;
  return { margin, minWidth, steps, width };
}

function BoardHeaders({ graph, entry }: { graph: Graph; entry?: Entry }) {
  const { margin, steps } = flowLayout(graph);
  return (
    <div
      className="absolute inset-x-0 top-1 z-10"
      style={{ marginLeft: margin.left, marginRight: margin.right + NODE_WIDTH }}
    >
      {graph.headers.map((node, i) => (
        <div key={node.kind + node.id} className="absolute" style={{ left: `${(100 * i) / steps}%` }}>
          <Header
            header={headingFor(node, entry)!}
            end={Boolean(node.entry)}
            assignments={graph.overlappingLabels && !entry}
          />
        </div>
      ))}
    </div>
  );
}

function columnGuide(node: FlowNode, x: number, top: number, focus?: Focus) {
  if (node.entry) return null;
  const header = headingFor(node, focus?.entry);
  if (!header) return null;
  return (
    <line
      x1={x}
      x2={x}
      y1={header.open || header.draft ? 65 : 50}
      y2={top - 6}
      stroke="var(--border)"
      strokeDasharray="2 3"
    />
  );
}

function nodeRenderer(total: number, emphasis: ReturnType<typeof emphasisOf>, focus?: Focus) {
  return (props: SankeyNodeProps) => {
    const { x, y, width, height, index, payload } = props;
    const node = payload as LaidOutNode;
    const first = node.depth === 0;
    const visible = Number(node.value);
    const amount = focus?.nodes[index] ?? visible;
    const lit = focus ? amount > 0 : emphasis?.node(index);
    // Recharts sizes the node by its visible paths. Visit counts may be higher.
    const scaledHeight = first || !visible ? height : (height * amount) / visible;
    const top = y + (height - scaledHeight) / 2;
    if (node.kind === "bridge") {
      const opacity = ribbonOpacity(lit);
      return (
        <rect
          x={x}
          y={top}
          width={width}
          height={scaledHeight}
          pointerEvents="none"
          fill="var(--color-journey)"
          opacity={opacity}
        />
      );
    }
    return (
      <g
        className={cn(
          "transition-opacity duration-200 ease-[cubic-bezier(0.22,1,0.36,1)] motion-reduce:transition-none",
          !first && lit === false && "opacity-30",
        )}
      >
        {columnGuide(node, x + width / 2, top, focus)}
        {node.entry && (
          <rect
            x={0}
            y={y + height / 2 - Math.max(height, 26) / 2}
            width={x + width + 3}
            height={Math.max(height, 26)}
            fill="transparent"
            className="cursor-pointer"
          />
        )}
        <rect
          x={x}
          y={top}
          width={width}
          opacity={first && lit === false ? 0.2 : 1}
          height={scaledHeight ? Math.max(scaledHeight, 2) : 0}
          rx={2}
          fill={`var(--color-${node.stage})`}
          className="cursor-pointer"
        />
        {nodeLabel(props, total, lit, focus)}
      </g>
    );
  };
}

// Keep the original hit targets fixed so the source stays under the pointer.
// Repack the selected paths around the centre of each existing node.
function bandCenter(node: SankeyNode, order: number[], index: number, counts: number[], scale: number) {
  const height = order.reduce((sum, i) => sum + counts[i], 0);
  const preceding = order.slice(0, order.indexOf(index)).reduce((sum, i) => sum + counts[i], 0);
  return MARGIN.top + node.y + node.dy / 2 + scale * (preceding + (counts[index] - height) / 2);
}
function band(props: SankeyLinkProps, link: FlowLink, focus?: Focus) {
  const { index, sourceY, targetY, linkWidth, payload } = props;
  if (!focus) return { sourceY, targetY, linkWidth, count: link.value };
  const counts = focus.links;
  const scale = linkWidth / link.value;
  return {
    sourceY: bandCenter(payload.source, payload.source.targetLinks, index, counts, scale),
    targetY: bandCenter(payload.target, payload.target.sourceLinks, index, counts, scale),
    linkWidth: scale * counts[index],
    count: counts[index],
  };
}
function renderBand(graph: Graph, emphasis: ReturnType<typeof emphasisOf>, focus?: Focus) {
  const { nodes, links } = graph;
  return (props: SankeyLinkProps) => {
    const { sourceX, targetX, sourceControlX, targetControlX, index } = props;
    const link = links[index];
    const { sourceY, targetY, linkWidth, count: tasks } = band(props, link, focus);
    const target = nodes[link.target];
    const tone = target.stage;
    const leak = tone === "archived" || tone === "rejected" || tone === "failed";
    const opacity = focus ? LINK_OPACITY.on : ribbonOpacity(emphasis?.link(link));
    const path = (a: number, b: number) =>
      `M${sourceX},${a} C${sourceControlX},${a} ${targetControlX},${b} ${targetX},${b}`;
    const d = path(sourceY, targetY);
    const hitPath = path(props.sourceY, props.targetY);
    const seconds = PULSE_SECONDS[index % PULSE_SECONDS.length];
    const count = tasks ? Math.max(1, Math.round((tasks / graph.summary.total) * PULSE_DENSITY)) : 0;
    return (
      <g>
        <path
          d={hitPath}
          fill="none"
          stroke="transparent"
          className="cursor-pointer"
          strokeWidth={Math.max(2, props.linkWidth)}
        />
        <path
          d={d}
          fill="none"
          pointerEvents="none"
          stroke={"var(--color-" + tone + ")"}
          strokeWidth={tasks ? Math.max(linkWidth, 1) : 0}
          opacity={opacity}
          className="transition-opacity duration-200 motion-reduce:transition-none"
        />
        <g
          aria-hidden="true"
          className="task-flow-pulses pointer-events-none transition-opacity duration-200 motion-reduce:transition-none"
          opacity={emphasis && !emphasis.link(link) ? 0.15 : 1}
        >
          {Array.from({ length: count }, (_, pulse) => {
            // Spread pulses across the band and along the loop, deterministically.
            const lane = (((pulse * 37 + index * 11) % 100) / 100 - 0.5) * linkWidth * 0.6;
            return (
              <circle
                key={pulse}
                cx={0}
                cy={lane}
                r={1.75}
                fill={`var(--color-${tone})`}
                fillOpacity={tone === "journey" ? 0.55 : 0.9}
                data-leak={leak ? "" : undefined}
                className="task-flow-pulse"
                style={
                  {
                    offsetPath: `path("${d}")`,
                    "--task-flow-dur": `${seconds}s`,
                    "--task-flow-delay": `${-((seconds * pulse) / count + index * 0.41)}s`,
                  } as CSSProperties
                }
              />
            );
          })}
        </g>
      </g>
    );
  };
}

type JourneyProps = {
  graph: Graph;
  entry?: Entry;
  onEntry: (entry?: Entry) => void;
};
export function JourneyFlow({ graph, entry, onEntry }: JourneyProps) {
  const panelRef = useRef<HTMLDivElement>(null);
  const [onscreen, setOnscreen] = useState(true);
  useEffect(() => {
    const panel = panelRef.current;
    if (!panel || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(([item]) => setOnscreen(item.isIntersecting));
    observer.observe(panel);
    return () => observer.disconnect();
  }, []);

  const { nodes, links } = graph;
  const { margin, minWidth, width } = flowLayout(graph);
  // Recharts reserves padding even for invisible nodes that span skipped columns.
  const singleColumn = graph.lastActiveDepth === 1;
  const height = singleColumn
    ? 204 + (graph.maxNodesPerDepth - 1) * NODE_PADDING
    : 464 + Math.max(0, graph.maxNodesPerDepth - 9) * NODE_PADDING;
  const [pointed, setPointed] = useState<{ graph: Graph; hover: Hover }>();
  const hover = pointed?.graph === graph ? pointed.hover : null;
  const focus = entry ? focusFor(graph, entry) : undefined;
  const emphasis = emphasisOf(hover, links);
  function updateHover(next: Hover) {
    const index = next?.type === "link" ? links[next.index].source : next?.index;
    const selected = index === undefined ? undefined : nodes[index].entry;
    onEntry(selected);
    setPointed({ graph, hover: selected ? null : next });
  }
  const renderNode = nodeRenderer(graph.summary.total, emphasis, focus);
  const renderLink = renderBand(graph, emphasis, focus);
  const readout = hover ? <FlowReadout graph={graph} hover={hover} /> : null;
  return (
    <div ref={panelRef} className="task-flow-sweep overflow-x-auto" data-task-flow-paused={onscreen ? undefined : ""}>
      <style>{MOTION_STYLE}</style>
      <div className="relative" style={{ minWidth, minHeight: MARGIN.top }}>
        <BoardHeaders graph={graph} entry={entry} />
        {links.length > 0 && (
          <ChartContainer
            config={CHART_CONFIG}
            className="aspect-auto"
            style={{ width, height }}
            initialDimension={{ width: Math.max(960, minWidth), height }}
            role="img"
            aria-label="Tasks by column and average time in each column"
          >
            <Sankey
              data={graph}
              nameKey="name"
              margin={margin}
              nodeWidth={NODE_WIDTH}
              nodePadding={NODE_PADDING}
              linkCurvature={0.5}
              sort={false}
              verticalAlign="top"
              align="left"
              node={renderNode}
              link={renderLink}
              onMouseEnter={(item, type) => updateHover({ type, index: item.index })}
              onMouseLeave={() => updateHover(null)}
            >
              <ChartTooltip
                cursor={false}
                isAnimationActive={false}
                content={
                  focus ? (
                    () => null
                  ) : (
                    <ChartTooltipContent
                      hideLabel
                      hideIndicator
                      className="min-w-52"
                      formatter={(_value, _name, _item, index) =>
                        // One readout per hover, written under the first entry.
                        index === 0 ? readout : null
                      }
                    />
                  )
                }
              />
            </Sankey>
          </ChartContainer>
        )}
      </div>
    </div>
  );
}
