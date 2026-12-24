import type { FactoriesFactoryIntake, FactoriesFactoryLine, FactoriesTaskLabel } from "@/api-client";
import { workspaceMCPClientDisplayName } from "@/lib/workspaceMCPClientConfig";
import type { WorkOrderFilterDimension } from "./useWorkOrderListState";
import { lineIntakeSourceForApiSource } from "../pages/lineIntakeModel";
import {
  CREATED_MANUALLY,
  INTAKE_PRESENTATION,
  type SplitRunIntakeKind,
} from "../pages/work-order-split-run/splitRunSource";
import {
  MANUAL_FILTER_VALUE,
  UNASSIGNED_FILTER_VALUE,
  visibleWorkOrderFilterLabels,
  visibleWorkOrderFilters,
  WORK_ORDER_FILTER_LABEL_META,
  type WorkOrderFilters,
  type WorkOrderListEntry,
} from "./workOrderListModel";
import { MCP_SOURCE_FILTER_PREFIX } from "./workOrderCardSource";
import { WORK_ORDER_BOARD_FILTER_STATUSES, getWorkOrderDisplayStatusMeta } from "./workOrderProgress";

/** One selectable value in a Filter submenu. */
export interface WorkOrderFilterOption {
  value: string;
  label: string;
  /** Status dot class, only set for the status dimension. */
  dot?: string;
}

/** One applied filter, rendered as a removable chip under the title bar. */
export interface WorkOrderFilterChip {
  dimension: WorkOrderFilterDimension;
  value: string;
  label: string;
}

export function buildStatusFilterOptions(): WorkOrderFilterOption[] {
  return WORK_ORDER_BOARD_FILTER_STATUSES.map((status) => {
    const meta = getWorkOrderDisplayStatusMeta(status);
    return { value: status, label: meta.filterLabel, dot: meta.dotClassName };
  });
}

export function buildLabelFilterOptions(showPullRequestMerge = false): WorkOrderFilterOption[] {
  return visibleWorkOrderFilterLabels(showPullRequestMerge).map((label) => ({
    value: label,
    label: WORK_ORDER_FILTER_LABEL_META[label].label,
  }));
}

export function buildLineFilterOptions(lines: FactoriesFactoryLine[]): WorkOrderFilterOption[] {
  return lines
    .filter((line): line is FactoriesFactoryLine & { id: string } => Boolean(line.id))
    .map((line) => ({ value: line.id, label: line.name?.trim() || "Untitled line" }));
}

/** People on at least one task or in extraPeople, sorted by name, with No Owner first. */
export function buildAssigneeFilterOptions(
  entries: WorkOrderListEntry[],
  extraPeople: Array<{ id?: string; name?: string }> = [],
): WorkOrderFilterOption[] {
  const byId = new Map<string, string>();
  for (const person of extraPeople) {
    if (person.id) {
      byId.set(person.id, person.name?.trim() || "Unknown");
    }
  }
  for (const entry of entries) {
    for (const assignee of entry.order.assignees ?? []) {
      if (assignee.id) {
        byId.set(assignee.id, assignee.name?.trim() || "Unknown");
      }
    }
  }

  const people = [...byId.entries()]
    .map(([value, label]) => ({ value, label }))
    .sort((a, b) => a.label.localeCompare(b.label));

  return [{ value: UNASSIGNED_FILTER_VALUE, label: "No Owner" }, ...people];
}

/**
 * Sources the factory can receive tasks from, plus Created manually.
 * Configured intakes drive the list so a tool with no tasks still appears.
 * Two intakes on the same tool collapse to one entry.
 */
export function buildSourceFilterOptions(
  intakes: FactoriesFactoryIntake[],
  entries: WorkOrderListEntry[],
): WorkOrderFilterOption[] {
  const ids = new Set<string>();
  for (const intake of intakes) {
    const source = lineIntakeSourceForApiSource(intake.source);
    if (source) {
      ids.add(source.id);
    }
  }
  for (const entry of entries) {
    ids.add(entry.sourceId);
  }
  ids.delete(MANUAL_FILTER_VALUE);

  const tools = [...ids]
    .map((value) => ({ value, label: sourceFilterLabel(value) }))
    .sort((a, b) => a.label.localeCompare(b.label));

  return [...tools, { value: MANUAL_FILTER_VALUE, label: CREATED_MANUALLY }];
}

export function sourceFilterLabel(sourceId: string): string {
  if (sourceId === MANUAL_FILTER_VALUE) {
    return CREATED_MANUALLY;
  }
  if (sourceId.startsWith(MCP_SOURCE_FILTER_PREFIX)) {
    return workspaceMCPClientDisplayName(sourceId.slice(MCP_SOURCE_FILTER_PREFIX.length)) || sourceId;
  }
  if (isSplitRunIntakeKind(sourceId)) {
    return INTAKE_PRESENTATION[sourceId].name;
  }
  return sourceId;
}

function isSplitRunIntakeKind(value: string): value is SplitRunIntakeKind {
  return value in INTAKE_PRESENTATION;
}

/**
 * Chip labels for every applied filter. Reads the labels back from the same
 * option lists the menu renders, so a chip can never disagree with the menu
 * entry that created it.
 */
export function buildWorkOrderFilterChips(
  filters: WorkOrderFilters,
  options: {
    lines: WorkOrderFilterOption[];
    taskLabels?: FactoriesTaskLabel[];
    sources: WorkOrderFilterOption[];
    assignees: WorkOrderFilterOption[];
    showPullRequestMerge?: boolean;
  },
): WorkOrderFilterChip[] {
  const visibleFilters = visibleWorkOrderFilters(filters, options.showPullRequestMerge ?? false);
  const lineLabels = toLabelMap(options.lines);
  const taskLabels = new Map(options.taskLabels?.map(({ id, name }) => [id, name]));
  const sourceLabels = toLabelMap(options.sources);
  const assigneeLabels = toLabelMap(options.assignees);

  return [
    ...visibleFilters.statuses.map((status) => ({
      dimension: "statuses" as const,
      value: status,
      label: `Status is ${getWorkOrderDisplayStatusMeta(status).filterLabel}`,
    })),
    ...visibleFilters.labels.map((label) => ({
      dimension: "labels" as const,
      value: label,
      label: `${options.taskLabels ? "Pull request ·" : "Label is"} ${WORK_ORDER_FILTER_LABEL_META[label].label}`,
    })),
    ...visibleFilters.taskLabelIds.map((id) => ({
      dimension: "taskLabelIds" as const,
      value: id,
      label: `Label · ${taskLabels.get(id) ?? "Unknown label"}`,
    })),
    ...visibleFilters.lineIds.map((lineId) => ({
      dimension: "lineIds" as const,
      value: lineId,
      label: `Line is ${lineLabels.get(lineId) ?? "Unknown line"}`,
    })),
    ...visibleFilters.sourceIds.map((sourceId) => ({
      dimension: "sourceIds" as const,
      value: sourceId,
      label:
        sourceId === MANUAL_FILTER_VALUE
          ? CREATED_MANUALLY
          : `Source is ${sourceLabels.get(sourceId) ?? sourceFilterLabel(sourceId)}`,
    })),
    ...visibleFilters.assigneeIds.map((assigneeId) => ({
      dimension: "assigneeIds" as const,
      value: assigneeId,
      label:
        assigneeId === UNASSIGNED_FILTER_VALUE ? "No Owner" : `Owner is ${assigneeLabels.get(assigneeId) ?? "Unknown"}`,
    })),
  ];
}

function toLabelMap(options: WorkOrderFilterOption[]): Map<string, string> {
  return new Map(options.map((option) => [option.value, option.label]));
}
