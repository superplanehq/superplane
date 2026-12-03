import { CircleCheck, CircleX, LoaderCircle, type LucideIcon } from "lucide-react";

import type { FactoriesWorkOrder, FactoriesWorkOrderExecution } from "@/api-client";

import { workOrderExecutionCreditFailure } from "./workOrderFailureReason";
import { getWorkOrderDisplayStatus } from "./workOrderProgress";
import { presentWorkOrderStatusNotes } from "./workOrderStatusNote";

/** Why a waiting task needs a person, or why it is addressing feedback. */
export type WorkOrderAttentionReason =
  | "approval"
  | "feedback"
  | "checks"
  | "checksPassed"
  | "fixesPaused"
  | "failed"
  | "stopped";

export const WORK_ORDER_ATTENTION_LABEL: Record<WorkOrderAttentionReason, string> = {
  approval: "Waiting for user review",
  feedback: "Addressing PR comments",
  checks: "Waiting on status checks",
  checksPassed: "Status checks passed",
  fixesPaused: "Automatic fixes paused",
  failed: "Run failed",
  stopped: "Stopped",
};

/** Filled status pill on task cards. Dark tones are opaque on the card surface. */
export const WORK_ORDER_CHIP_CLASSNAME =
  "inline-flex h-5 max-w-full shrink-0 items-center gap-1 rounded-full px-2 text-xs leading-5 font-medium";

export const WORK_ORDER_CHIP_TONE = {
  amber: "bg-amber-500/15 text-amber-800 dark:bg-[#433b27] dark:text-[#e9c686]",
  blue: "bg-blue-500/15 text-blue-800 dark:bg-[#283a4a] dark:text-[#a9ceff]",
  green: "bg-emerald-500/15 text-emerald-800 dark:bg-[#293d2d] dark:text-[#a5dfbd]",
  red: "bg-red-500/15 text-red-800 dark:bg-[#452f2c] dark:text-[#f5b0a9]",
  purple: "bg-purple-500/15 text-purple-800 dark:bg-[#3b2e43] dark:text-[#d5b4ef]",
  slate: "bg-slate-500/15 text-slate-800 dark:bg-[#30373b] dark:text-[#c3ccd1]",
} as const;

const LEGACY_WORK_ORDER_CHIP_CLASSNAME =
  "inline-flex max-w-full shrink-0 items-center gap-1 rounded-full border px-2 py-0.5 text-[10px] font-medium";

const LEGACY_WORK_ORDER_CHIP_TONE: Record<keyof typeof WORK_ORDER_CHIP_TONE, string> = {
  amber: "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-400",
  blue: "border-blue-500/30 bg-blue-500/10 text-blue-700 dark:text-blue-400",
  green: "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
  red: "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-400",
  purple: "border-purple-500/30 bg-purple-500/10 text-purple-700 dark:text-purple-400",
  slate: "border-slate-500/30 bg-slate-500/10 text-slate-700 dark:text-slate-400",
};

/** Task card pill classes. The filled pills belong to the stage runs design. */
export function workOrderChipStyle(stageRunDesign: boolean) {
  return stageRunDesign
    ? { base: WORK_ORDER_CHIP_CLASSNAME, tone: WORK_ORDER_CHIP_TONE }
    : { base: LEGACY_WORK_ORDER_CHIP_CLASSNAME, tone: LEGACY_WORK_ORDER_CHIP_TONE };
}

export const WORK_ORDER_ATTENTION_CHIP_CLASSNAME: Record<WorkOrderAttentionReason, string> = {
  approval: "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-400",
  feedback: "border-blue-500/30 bg-blue-500/10 text-blue-700 dark:text-blue-400",
  checks: "border-blue-500/30 bg-blue-500/10 text-blue-700 dark:text-blue-400",
  checksPassed: "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
  fixesPaused: "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-400",
  failed: "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-400",
  stopped: "border-slate-500/40 bg-slate-500/15 text-slate-800 dark:text-slate-300",
};

export const STAGE_RUN_ATTENTION_CHIP_CLASSNAME: Record<WorkOrderAttentionReason, string> = {
  approval: WORK_ORDER_CHIP_TONE.amber,
  feedback: WORK_ORDER_CHIP_TONE.blue,
  checks: WORK_ORDER_CHIP_TONE.blue,
  checksPassed: WORK_ORDER_CHIP_TONE.green,
  fixesPaused: WORK_ORDER_CHIP_TONE.amber,
  failed: WORK_ORDER_CHIP_TONE.red,
  stopped: WORK_ORDER_CHIP_TONE.slate,
};

export const WORK_ORDER_ATTENTION_ICON: Record<WorkOrderAttentionReason, LucideIcon> = {
  approval: CircleCheck,
  feedback: LoaderCircle,
  checks: LoaderCircle,
  checksPassed: CircleCheck,
  fixesPaused: CircleX,
  failed: CircleX,
  stopped: CircleX,
};

/**
 * Maps a task to attention reasons. Closed failed orders and waiting
 * orders with a failed latest step are Run failed. A cancelled latest
 * step is Stopped. An exclusive or discussion PR-feedback run is
 * Addressing PR comments. An active concurrent check wait is Waiting
 * on status checks and hides user review. A check handler at its attempt
 * limit is Automatic fixes paused and hides user review. A finished
 * passed check wait is Status checks passed. A visible status note is
 * Waiting for user review.
 * Waiting with no note returns none. Other statuses return none.
 * The note body is not classified.
 */
export function getWorkOrderAttentionReasons(
  order: FactoriesWorkOrder,
  options: {
    addressingFeedback?: boolean;
    waitingOnChecks?: boolean;
    checksPassed?: boolean;
    fixesPaused?: boolean;
  } = {},
): WorkOrderAttentionReason[] {
  const status = getWorkOrderDisplayStatus(order);
  if (status === "failed") {
    return ["failed"];
  }
  if (status !== "waiting") {
    return [];
  }

  const latest = latestExecution(order);
  if (latest?.result === "RESULT_FAILED") {
    return ["failed"];
  }
  if (latest?.result === "RESULT_CANCELLED") {
    return ["stopped"];
  }
  if (options.addressingFeedback) {
    return ["feedback"];
  }
  if (options.waitingOnChecks) {
    return ["checks"];
  }
  if (options.fixesPaused) {
    return ["fixesPaused"];
  }

  const reasons: WorkOrderAttentionReason[] = [];
  const notes = presentWorkOrderStatusNotes(order.statusNotes, status);
  if (notes.length > 0) {
    reasons.push("approval");
  }
  if (options.checksPassed) {
    reasons.push("checksPassed");
  }
  return reasons;
}

export function getWorkOrderAttentionReason(
  order: FactoriesWorkOrder,
  options: {
    addressingFeedback?: boolean;
    waitingOnChecks?: boolean;
    checksPassed?: boolean;
    fixesPaused?: boolean;
  } = {},
): WorkOrderAttentionReason | null {
  return getWorkOrderAttentionReasons(order, options)[0] ?? null;
}

/**
 * Chip label for a failed task. A latest step that SuperPlane hosted credit
 * blocked shows the credit reason. Other failures show Run failed.
 */
export function getWorkOrderFailedAttentionLabel(order: FactoriesWorkOrder): string {
  return workOrderExecutionCreditFailure(latestExecution(order))?.label ?? WORK_ORDER_ATTENTION_LABEL.failed;
}

function latestExecution(order: FactoriesWorkOrder): FactoriesWorkOrderExecution | null {
  let latest: FactoriesWorkOrderExecution | null = null;
  let latestMs = Number.NEGATIVE_INFINITY;

  for (const dispatch of order.lineDispatches ?? []) {
    for (const execution of dispatch.stepExecutions ?? []) {
      const at = Date.parse(execution.updatedAt ?? execution.createdAt ?? "") || 0;
      if (at >= latestMs) {
        latest = execution;
        latestMs = at;
      }
    }
  }

  return latest;
}
