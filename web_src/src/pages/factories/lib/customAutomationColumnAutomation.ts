import type { FactoriesWorkOrder } from "@/api-client";

import { CUSTOM_AUTOMATION_CATALOG_ID } from "./columnAutomationCatalog";
import type { ColumnAutomation } from "./columnAutomations";
import {
  customAutomationColumn,
  customAutomationModeCopy,
  type CustomAutomationColumn,
  type CustomAutomationMode,
} from "./customAutomation";

export function customAutomationColumnAutomation(
  app: {
    id?: string;
    name?: string;
    columnKey?: string;
    templateId?: string;
    customAutomationMode?: CustomAutomationMode;
    customAutomationIcon?: string;
    customAutomationCronExpression?: string;
    customAutomationTriggers?: Array<{ mode: CustomAutomationMode; cronExpression?: string; runContext?: string[] }>;
    customAutomationRunsOnTask?: boolean;
  },
  workOrders: FactoriesWorkOrder[],
  runningCountForApp: (appId: string | undefined, orders: FactoriesWorkOrder[]) => number,
): ColumnAutomation | null {
  const id = app.id?.trim();
  if (!id) {
    return null;
  }
  const columnKey = customAutomationColumn(app.columnKey);
  const listed = app.customAutomationTriggers ?? [];
  const hasSchedule =
    listed.some((trigger) => trigger.mode === "scheduled") || app.customAutomationMode === "scheduled";
  const primary = primaryCustomAutomationMode(app.customAutomationMode, listed);
  const copy = customAutomationModeCopy(primary, columnKey);
  const trigger = customAutomationTriggerSummary(app, listed, columnKey, copy.trigger);
  return {
    id: `custom-automation-${id}`,
    kind: "custom-verification",
    taskStageTargets: customAutomationTaskStageTargets(primary, columnKey, hasSchedule),
    name: app.name?.trim() || "Custom automation",
    trigger,
    action: copy.action,
    iconSrc: "",
    iconAlt: "",
    iconName: app.customAutomationIcon,
    health: "healthy",
    runningCount: runningCountForApp(id, workOrders),
    catalogId: CUSTOM_AUTOMATION_CATALOG_ID,
    canvasId: id,
    columnKey,
    canRunNow:
      (columnKey === "backlog" && hasSchedule) || canRunManuallyFromColumn(columnKey, app, listed) ? true : undefined,
  };
}

function canRunManuallyFromColumn(
  column: CustomAutomationColumn,
  app: { customAutomationRunsOnTask?: boolean; customAutomationMode?: CustomAutomationMode },
  triggers: Array<{ mode: CustomAutomationMode; runContext?: string[] }>,
): boolean {
  if (column !== "backlog" && column !== "verify") return false;
  if (triggers.length > 0) {
    return triggers.some(
      (trigger) =>
        trigger.mode === "manual" &&
        (trigger.runContext?.length
          ? trigger.runContext.includes("workspace")
          : app.customAutomationRunsOnTask === false),
    );
  }
  return app.customAutomationRunsOnTask === false && (app.customAutomationMode ?? "manual") === "manual";
}

function customAutomationTaskStageTargets(
  mode: CustomAutomationMode,
  columnKey: CustomAutomationColumn,
  hasSchedule: boolean,
): string[] | undefined {
  if (hasSchedule) return undefined;
  if (mode === "leave") return ["backlog", "phase-0", "verify", "done"];
  if (mode === "automatic" && columnKey !== "verify") return ["backlog", "phase-0", "done"];
  return undefined;
}

function primaryCustomAutomationMode(
  saved: CustomAutomationMode | undefined,
  listed: Array<{ mode: CustomAutomationMode }>,
): CustomAutomationMode {
  if (listed.some((trigger) => trigger.mode === "automatic")) {
    return "automatic";
  }
  if (listed.some((trigger) => trigger.mode === "leave")) {
    return "leave";
  }
  if (listed.some((trigger) => trigger.mode === "scheduled")) {
    return "scheduled";
  }
  if (listed.some((trigger) => trigger.mode === "webhook")) {
    return "webhook";
  }
  return saved ?? "manual";
}

function customAutomationTriggerSummary(
  app: { customAutomationMode?: CustomAutomationMode; customAutomationCronExpression?: string },
  listed: Array<{ mode: CustomAutomationMode; cronExpression?: string; runContext?: string[] }>,
  columnKey: CustomAutomationColumn,
  fallback: string,
): string {
  if (listed.length > 1) {
    return listed.map((item) => customAutomationTriggerLabel(item, columnKey)).join(", ");
  }
  if (app.customAutomationMode === "scheduled" && app.customAutomationCronExpression) {
    return `On schedule: ${app.customAutomationCronExpression}`;
  }
  return fallback;
}

function customAutomationTriggerLabel(
  item: { mode: CustomAutomationMode; cronExpression?: string },
  columnKey: CustomAutomationColumn,
): string {
  if (item.mode === "scheduled" && item.cronExpression) {
    return `On schedule: ${item.cronExpression}`;
  }
  return customAutomationModeCopy(item.mode, columnKey).trigger;
}
