import type { PullRequestReviewTone } from "../splitRunPullRequestReview";

/**
 * Colors and surfaces of the stage board design. Dark values come from the
 * design file. Light values use the nearest Tailwind tones.
 */
export const STAGE_TONE = {
  passed: "text-emerald-700 dark:text-[#A9DDC3]",
  passedIcon: "text-emerald-600 dark:text-[#99CFAF]",
  running: "text-sky-700 dark:text-[#ACD0F4]",
  failed: "text-red-600 dark:text-[#F3ADAA]",
  waiting: "text-amber-700 dark:text-[#ECC78B]",
  link: "text-sky-700 dark:text-[#ACD0F4]",
} as const;

export const STAGE_MARKER = {
  completed: "bg-emerald-500/15 text-emerald-700 dark:bg-[#303A35] dark:text-[#99CFAF]",
  running: "bg-sky-500/15 text-sky-700 dark:bg-[#263946] dark:text-[#ACD0F4]",
  waiting: "bg-amber-500/15 text-amber-700 dark:bg-[#3A3326] dark:text-[#ECC78B]",
  failed: "bg-red-500/15 text-red-700 dark:bg-[#3A2A29] dark:text-[#F3ADAA]",
  cancelled: "bg-muted text-muted-foreground dark:bg-[#303A35] dark:text-[#9DA6A2]",
  pending: "bg-muted text-muted-foreground dark:bg-[#303A35] dark:text-[#9DA6A2]",
} as const;

/** A count or "1 agent run" chip next to a title. */
export const STAGE_CHIP =
  "h-5 min-w-5 justify-center rounded-[4px] border-0 bg-muted px-1.5 text-[12px] font-normal text-muted-foreground dark:bg-[#2B3032]";

export const STAGE_COLUMN_LAYOUT = {
  item: "not-last:!pb-3",
  rail: "!bg-border",
  title: "text-[15px] font-semibold",
  badge: STAGE_CHIP,
  content: "mt-1.5",
};

/** The status panel is one flat surface. Its sections carry no fill, border, or shadow of their own. */
export const STAGE_PANEL =
  "[--frame-radius:var(--radius-sm)] [--frame-panel-radius:var(--radius-sm)] bg-card [--frame-panel-bg:transparent] [--frame-panel-border-color:transparent] dark:bg-[#1D2123] dark:[--frame-border-color:#353A3D] [&>[data-slot=frame-panel]]:shadow-none [&>[data-slot=frame-panel]]:before:hidden";

/** Card and row titles on the stage rail. */
export const STAGE_TITLE = "text-[14px] leading-5";

/** A card on the stage rail: small radius, solid fill. */
export const STAGE_CARD = "[--frame-radius:var(--radius-sm)] dark:bg-[#202426] dark:[--frame-border-color:#303638]";

/** The Intake row: an outline on the popup background. */
export const STAGE_OUTLINE_CARD =
  "[--frame-radius:var(--radius-sm)] bg-transparent dark:bg-transparent dark:[--frame-border-color:#353A3D]";

export const STAGE_FAILED_PANEL =
  "rounded-[4px] border border-red-500/30 bg-red-500/[0.06] dark:border-[#60433F] dark:bg-[#292120]";

export const STAGE_SECONDARY_BUTTON = "dark:border-[#353A3D] dark:bg-[#292D30] dark:hover:bg-[#30353A]";

export const STAGE_REVIEW_BUTTON =
  "w-full justify-start border border-emerald-700/30 bg-emerald-600/10 font-medium text-emerald-900 shadow-none hover:bg-emerald-600/15 " +
  "dark:border-[#365B4B] dark:bg-[#274737] dark:text-foreground dark:hover:bg-[#2D5240]";

export const STAGE_REVIEW_BUTTON_BY_TONE: Record<PullRequestReviewTone, string> = {
  ready: STAGE_REVIEW_BUTTON,
  waiting:
    "w-full justify-start border border-amber-700/30 bg-amber-600/10 font-medium text-amber-950 shadow-none hover:bg-amber-600/15 " +
    "dark:border-[#63502F] dark:bg-[#3A301F] dark:text-foreground dark:hover:bg-[#463A26]",
  failed:
    "w-full justify-start border border-red-700/30 bg-red-600/10 font-medium text-red-900 shadow-none hover:bg-red-600/15 " +
    "dark:border-[#6B3F3B] dark:bg-[#3E2423] dark:text-foreground dark:hover:bg-[#4B2B2A]",
};

export const STAGE_REVIEW_CARD =
  "rounded-[4px] border border-emerald-700/20 bg-emerald-500/5 p-3 dark:border-[#353A3D] dark:bg-[#202B26]";

export const STAGE_REVIEW_CARD_BY_TONE: Record<PullRequestReviewTone, string> = {
  ready: STAGE_REVIEW_CARD,
  waiting: "rounded-[4px] border border-amber-700/25 bg-amber-500/[0.06] p-3 dark:border-[#5C4C30] dark:bg-[#2A251C]",
  failed: `${STAGE_FAILED_PANEL} p-3`,
};

export const STAGE_CHECK_SQUARE: Record<"positive" | "neutral" | "caution" | "critical", string> = {
  positive: "bg-emerald-500 dark:bg-[#99CFAF]",
  neutral: "bg-slate-400 dark:bg-[#9DA6A2]",
  caution: "bg-amber-500 dark:bg-[#ECC78B]",
  critical: "bg-red-500 dark:bg-[#F3ADAA]",
};

/** One small square per check, in the stage check tones. */
export const STAGE_CHECK_SQUARES = {
  barClassName: "size-[9px] rounded-[1px]",
  tone: STAGE_CHECK_SQUARE,
  className: "shrink-0 gap-[2.5px]",
};
