import type {
  FactoriesFactoryMetricTaskTransition as Transition,
  FactoriesFactoryMetricTaskVisit as ColumnVisit,
  FactoriesFactoryMetricVelocityPeriod as Period,
  FactoriesFactoryMetricVelocityTotals as Totals,
} from "@/api-client";
import { formatCompactDuration } from "@/lib/duration";
import { formatCount } from "./metricsReport";

export const flowViews = [
  { id: "Total", label: "Total", tooltip: "Show all tasks together" },
  { id: "Sources", label: "Sources", tooltip: "Group tasks by source" },
  { id: "Labels", label: "Labels", tooltip: "Group tasks by label" },
  { id: "People", label: "People", tooltip: "Group tasks by owner" },
] as const;
export type FlowView = (typeof flowViews)[number]["id"];

const exits = [
  { id: "completed", name: "Completed", color: "bg-success" },
  { id: "rejected", name: "Rejected", color: "bg-destructive" },
  { id: "failed", name: "Failed", color: "bg-red-600" },
  { id: "archived", name: "Archived", color: "bg-slate-400" },
] as const;
export const statuses = [
  ...exits,
  { id: "open", name: "Open", color: "bg-sky-500" },
  { id: "draft", name: "Draft", color: "bg-indigo-400" },
] as const;

type Outcome = (typeof exits)[number]["id"];
type Status = (typeof statuses)[number]["id"];
type Summary = Record<Status | "total" | "paths", number>;
type Measure = { tasks: number; timed: number; seconds: number };
type Visit = Measure & { open: number; draft: number };
type Move = Measure & { from: string; to: string; outcome: string };
export type Entry = {
  name: string;
  summary: Summary;
  visits: Map<string, Visit>;
  moves: Map<string, Move>;
  done: Measure;
};

export type FlowNode = {
  id: string;
  name: string;
  stage: "journey" | Outcome;
  stats: Measure;
  kind: "entry" | "column" | "outcome" | "bridge";
  heading?: string;
  entry?: Entry;
  archivedFrom?: string;
  draft?: number;
  open?: number;
  done?: Measure;
  originCount?: number;
  assignments?: boolean;
};
export type FlowLink = {
  source: number;
  target: number;
  value: number;
  from: string;
  to: string;
  stats: Measure;
  timedIn: string;
  originCount: number;
  countFor: (entry: Entry) => number;
};
export type Graph = {
  nodes: FlowNode[];
  links: FlowLink[];
  summary: Summary;
  headers: FlowNode[];
  lastActiveDepth: number;
  maxNodesPerDepth: number;
  overlappingLabels: boolean;
};

export function averageDuration({ timed, seconds }: Measure) {
  return timed ? formatCompactDuration((1000 * seconds) / timed) || "< 1s" : "—";
}

function countOnly(tasks: number): Measure {
  return { tasks, timed: 0, seconds: 0 };
}

function accumulate(measure: Measure, sample: Transition | ColumnVisit) {
  measure.tasks += sample.tasks ?? 0;
  measure.timed += sample.timedTasks ?? 0;
  measure.seconds += sample.totalSeconds ?? 0;
}

function moveKey(from: string, to: string, outcome: string) {
  return JSON.stringify([from, to, outcome]);
}

// A return or a board reorder can hide a visit from the forward-only paths.
function addVisit(entry: Entry, sample: ColumnVisit) {
  if (!sample.columnKey) return;
  const visit = entry.visits.get(sample.columnKey) ?? { ...countOnly(0), draft: 0, open: 0 };
  accumulate(visit, sample);
  visit.open += sample.open ?? 0;
  visit.draft += sample.draft ?? 0;
  entry.visits.set(sample.columnKey, visit);
}

function addTransition(entry: Entry, transition: Transition) {
  const { fromColumn: from = "", toColumn: to = "", outcome = "" } = transition;
  if (!transition.tasks || outcome === "draft" || outcome === "open") return;
  if (!from) entry.summary.paths += transition.tasks;
  const key = moveKey(from, to, outcome);
  const move = entry.moves.get(key) ?? { from, to, outcome, ...countOnly(0) };
  accumulate(move, transition);
  entry.moves.set(key, move);
}

// Keep the timed denominators when combining small groups. Averaging the
// row averages would bias the column time towards low-volume sources.
function aggregate(name: string, rows: Totals[]): Entry {
  const summary: Summary = { total: 0, paths: 0, completed: 0, rejected: 0, failed: 0, archived: 0, open: 0, draft: 0 };
  const entry: Entry = { name, summary, visits: new Map(), moves: new Map(), done: countOnly(0) };
  for (const { taskFlow, createdTasks } of rows) {
    if (!createdTasks) continue;
    summary.total += createdTasks.total ?? 0;
    for (const { id } of statuses) summary[id] += createdTasks[id] ?? 0;
    summary.rejected += createdTasks.prClosed ?? 0;
    if (!taskFlow) continue;
    entry.done.timed += taskFlow.timedClosures ?? 0;
    entry.done.seconds += taskFlow.totalCloseSeconds ?? 0;
    for (const visit of taskFlow.visits ?? []) addVisit(entry, visit);
    for (const transition of taskFlow.transitions ?? []) addTransition(entry, transition);
  }
  entry.done.tasks = summary.completed + summary.rejected + summary.failed;
  return entry;
}

function groupedEntries(period: Period, view: Exclude<FlowView, "Total">) {
  const byView = { Sources: period.sources, Labels: period.labels, People: period.people };
  const rows = (byView[view] ?? [])
    .filter((row) => row.totals?.createdTasks?.total)
    .sort((a, b) => (b.totals?.createdTasks?.total ?? 0) - (a.totals?.createdTasks?.total ?? 0));
  const totals = rows.map((row) => row.totals!);
  const top = rows.length > 8 ? 7 : rows.length;
  const entries = rows.slice(0, top).map((row, i) => aggregate(row.name || "Unknown", [totals[i]]));
  if (top < rows.length) entries.push(aggregate("Other", totals.slice(top)));
  // Keep direct arrivals near the top so they cross fewer paths.
  const direct = (e: Entry) => 1 - (e.visits.get("backlog")?.tasks ?? 0) / e.summary.total;
  entries.sort((a, b) => direct(b) - direct(a));
  return { entries, totals };
}

type Column = { key: string; name: string };
type Path = { from: FlowNode; to: FlowNode; move: Move; countFor: FlowLink["countFor"] };

function stageNodes(columns: Column[], all: Entry): FlowNode[] {
  return columns.map(({ key, name }) => {
    const visit = all.visits.get(key);
    return {
      id: key,
      name,
      kind: "column",
      stage: "journey",
      stats: visit ?? countOnly(0),
      heading: name,
      open: visit?.open,
      draft: visit?.draft,
    };
  });
}

function outcomeNodes(all: Entry, doneName: string): FlowNode[] {
  const nodes: FlowNode[] = [];
  for (const { id, name } of exits) {
    if (id === "archived" || !all.summary[id]) continue;
    const first = nodes.length === 0;
    nodes.push({
      id,
      name,
      kind: "outcome",
      stage: id,
      stats: countOnly(all.summary[id]),
      heading: first ? doneName : undefined,
      done: first ? all.done : undefined,
    });
  }
  return nodes;
}

type Segment = { source: FlowNode; target: FlowNode; path: Path };

function indexGraph(lanes: FlowNode[][], segments: Segment[]) {
  // Keep archive labels below paths that continue through this column.
  const nodes = lanes.flatMap((lane) =>
    lane.sort((a, b) => Number(a.stage === "archived") - Number(b.stage === "archived")),
  );
  const indices = new Map(nodes.map((n, i) => [n, i]));
  const links: FlowLink[] = segments.map(({ source, target, path: { from, to, move, countFor } }) => ({
    source: indices.get(source)!,
    target: indices.get(target)!,
    value: move.tasks,
    from: from.name,
    to: to.name,
    timedIn: move.from ? from.name : to.name,
    originCount: from.stats.tasks,
    stats: move,
    countFor,
  }));
  const lastActiveDepth = lanes.reduce((last, lane, depth) => (lane.length ? depth : last), 0);
  return { nodes, links, lastActiveDepth, maxNodesPerDepth: Math.max(...lanes.map((lane) => lane.length)) };
}

function combinedEntryPath(all: Entry, { from, to }: Path): Path {
  const key = moveKey("", to.id, "");
  return {
    from: { ...from, name: all.name, stats: countOnly(all.summary.total) },
    to,
    move: all.moves.get(key)!,
    countFor: (entry) => entry.moves.get(key)?.tasks ?? 0,
  };
}

// Recharts assigns depth by the longest path. Route skips through invisible
// waypoints so each board column keeps its place, even with direct imports.
function layoutPaths(starts: FlowNode[], columns: FlowNode[], ends: FlowNode[], paths: Path[], all: Entry) {
  // Keep the headings for all columns. Recharts places isolated nodes among
  // the sources, so only include nodes connected by a visible path.
  const connected = new Set(paths.flatMap(({ from, to }) => [from, to]));
  const lanes = [starts, ...columns.map((node) => [node]), ends].map((lane) => lane.filter((n) => connected.has(n)));
  const direct = new Map<FlowNode, FlowNode>();
  const segments: Segment[] = [];
  for (const path of paths) {
    const { from, to } = path;
    const start = columns.indexOf(from) + 1;
    const end =
      to.kind === "column" ? columns.indexOf(to) + 1 : to.stage === "archived" ? start + 1 : columns.length + 1;
    if (end <= start) continue;
    if (to.stage === "archived") lanes[end].push(to);
    // Share the bypass to each direct destination across all sources.
    const bypass = direct.get(to);
    if (!start && bypass) {
      segments.push({ source: from, target: bypass, path });
      continue;
    }
    let previous = from;
    const segment = start === 0 && end > 1 ? combinedEntryPath(all, path) : path;
    for (let depth = start + 1; depth < end; depth++) {
      const bridge: FlowNode = {
        id: "bridge-" + segments.length,
        name: to.name,
        kind: "bridge",
        stage: to.stage,
        stats: segment.move,
      };
      if (start) lanes[depth].push(bridge);
      else lanes[depth].unshift(bridge);
      if (!start && depth === 1) direct.set(to, bridge);
      segments.push({ source: previous, target: bridge, path: previous === from ? path : segment });
      previous = bridge;
    }
    segments.push({ source: previous, target: to, path: segment });
  }
  return indexGraph(lanes, segments);
}

function departurePaths(all: Entry, columns: FlowNode[], ends: FlowNode[]) {
  const paths: Path[] = [];
  for (const [key, move] of all.moves) {
    if (!move.from) continue;
    const from = columns.find((n) => n.id === move.from);
    if (!from) continue;
    let to = move.to ? columns.find((n) => n.id === move.to) : ends.find((n) => n.stage === move.outcome);
    if (move.outcome === "archived") {
      to = {
        id: "archived-" + from.id,
        name: "Archived",
        archivedFrom: from.name,
        stage: "archived",
        kind: "outcome",
        stats: move,
      };
    }
    if (to) paths.push({ from, to, move, countFor: (entry) => entry.moves.get(key)?.tasks ?? 0 });
  }
  return paths;
}

function flowSelection(period: Period, view: FlowView) {
  const totals = period.totals ? [period.totals] : [];
  if (view === "Total") {
    const all = aggregate("All tasks", totals);
    return { entries: [all], all, overlappingLabels: false };
  }
  const grouped = groupedEntries(period, view);
  const overlappingLabels = view === "Labels" && !!period.totals?.createdTasks?.overlappingLabels;
  // A label view counts assignments along the entire path, including the
  // outcomes. Total always uses the distinct tasks from the workspace.
  const all = aggregate("All tasks", grouped.totals);
  return { entries: grouped.entries, all, overlappingLabels };
}

export function buildTaskFlow(period: Period, view: FlowView): Graph | null {
  if (!period.taskColumns?.length) return null;
  const { all, entries, overlappingLabels } = flowSelection(period, view);
  if (!entries.length) return null;
  const board = stageNodes(
    period.taskColumns.flatMap(({ key, name }) => (key ? [{ key, name: name || key }] : [])),
    all,
  );
  const done = board.find((column) => column.id === "done");
  const columns = board.filter((column) => column !== done);
  const ends = outcomeNodes(all, done?.name ?? "Done");
  const paths = departurePaths(all, columns, ends);
  const starts = entries.map(
    (entry, i): FlowNode => ({
      id: "entry-" + i,
      name: entry.name,
      entry: view === "Total" ? undefined : entry,
      stage: "journey",
      kind: "entry",
      stats: countOnly(entry.summary.total),
      originCount: all.summary.total,
      assignments: overlappingLabels,
      heading: i === 0 ? view : undefined,
    }),
  );
  for (const [i, entry] of entries.entries()) {
    for (const move of entry.moves.values()) {
      if (move.from) continue;
      const to = columns.find((n) => n.id === move.to);
      if (to) paths.push({ from: starts[i], to, move, countFor: (selected) => (selected === entry ? move.tasks : 0) });
    }
  }
  const layout = layoutPaths(starts, columns, ends, paths, all);
  // A single board heading covers all the separate outcomes in Done.
  const headers = [starts[0], ...columns];
  const terminal = ends[0] ?? done;
  if (terminal) headers.push(terminal);
  return { ...layout, headers, summary: all.summary, overlappingLabels };
}

export function focusFor(graph: Graph, entry: Entry) {
  const links = graph.links.map((link) => link.countFor(entry));
  const nodes = graph.nodes.map((n) => (n.entry === entry ? entry.summary.total : 0));
  graph.links.forEach((link, i) => {
    nodes[link.target] += links[i];
  });
  return { entry, links, nodes };
}
export type Focus = ReturnType<typeof focusFor>;

export type ColumnHeader = {
  title: string;
  count?: number;
  timedTasks?: number;
  value: string;
  focal: boolean;
  note: string;
  draft?: number;
  open?: number;
};
function groupSize(node: FlowNode, entry?: Entry) {
  const count = entry?.summary.total ?? node.originCount ?? node.stats.tasks;
  const unit = !entry && node.assignments ? "assignment" : "task";
  return formatCount(count) + " " + unit + (count === 1 ? "" : "s");
}

export function headingFor(node: FlowNode, entry?: Entry): ColumnHeader | undefined {
  if (!node.heading) return;
  if (node.kind === "entry") {
    return { title: node.heading, value: groupSize(node, entry), focal: false, note: "" };
  }
  if (node.kind === "outcome") {
    const done = entry?.done ?? node.done!;
    return {
      title: node.heading,
      count: done.tasks,
      timedTasks: done.timed,
      value: averageDuration(done),
      focal: true,
      note: "to close",
    };
  }
  const visit = entry?.visits.get(node.id);
  const measure = entry ? (visit ?? countOnly(0)) : node.stats;
  const selected = entry ? visit : node;
  return {
    title: node.heading,
    count: measure.tasks,
    timedTasks: measure.timed,
    value: averageDuration(measure),
    focal: false,
    note: "",
    open: selected?.open,
    draft: selected?.draft,
  };
}

export function lineageOf(upFrom: number, downFrom: number, links: FlowLink[]) {
  const up = new Set([upFrom]);
  const down = new Set([downFrom]);
  const walk = (set: Set<number>, from: "source" | "target") => {
    const to = from === "source" ? "target" : "source";
    for (const index of set) for (const link of links) if (link[from] === index) set.add(link[to]);
  };
  walk(up, "target");
  walk(down, "source");
  return { up, down };
}
