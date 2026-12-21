import { cn } from "@/lib/utils";

import type { ScoreBandTone } from "../../../workOrders/ScoreEvidence";
import type { SurveyFormStyle } from "../../planningSurveyFormStyle";
import { STAGE_SECONDARY_BUTTON, STAGE_TONE } from "./stageBoardTone";

/** Planning chat styles for the stage board design. */

/** `sp-chat-outgoing` keeps the description fade; the surface variable matches the solid dark fill. */
export const STAGE_USER_BUBBLE =
  "sp-chat-outgoing rounded-[10px] px-3.5 py-2 text-[14px] leading-5 dark:[--sp-chat-outgoing-surface:#2A2D30] dark:!bg-[#2A2D30]";

export const STAGE_AGENT_TEXT = "text-[15px] leading-[22px]";

/** The plan card: an outline on the popup background. */
export const STAGE_PLAN_CARD =
  "[--frame-radius:var(--radius-sm)] bg-transparent [--frame-panel-bg:transparent] dark:bg-transparent dark:[--frame-border-color:#2C3032] dark:[--frame-panel-border-color:#2C3032]";

export const STAGE_SCORE_TONE: ScoreBandTone = {
  band: { High: STAGE_TONE.passed, Medium: STAGE_TONE.waiting, Low: STAGE_TONE.failed },
  squareClassName: "size-[9px] rounded-[1px]",
};

const STAGE_SURVEY_QUIET_ACTION = "h-8 px-0 text-[13px] hover:bg-transparent dark:hover:bg-transparent";

/** The survey sits in the composer slot as a green-tint card with separate option rows. */
export const STAGE_SURVEY_STYLE: SurveyFormStyle = {
  wrapper: "sp-survey-enter",
  card: "rounded-[6px] border border-emerald-900/15 bg-emerald-50/60 px-[15px] pt-3 pb-1.5 dark:border-[#2D342F] dark:bg-[#212723]",
  counter: "text-[12px] leading-4 text-muted-foreground",
  question: "text-[15px] leading-5 font-semibold text-foreground",
  questionIcon: false,
  options: "mt-2.5 flex flex-col gap-2.5",
  option:
    "h-auto min-h-[33px] w-full justify-between gap-2 whitespace-normal rounded-[4px] border px-3.5 py-1.5 text-left text-[13px] font-normal text-foreground shadow-none",
  optionIdle:
    "border-border bg-background hover:bg-muted/50 dark:border-[#272B2C] dark:bg-[#151817] dark:hover:bg-[#1A1E1C]",
  optionSelected: "border-emerald-700/40 bg-background dark:border-[#758A7F] dark:bg-[#151817]",
  optionLabel: "flex min-w-0 items-center gap-1.5",
  badge: "shrink-0",
  input:
    "h-[37px] rounded-[4px] border-border bg-background shadow-none has-[[data-slot=input-group-control]:focus-visible]:border-emerald-700/50 has-[[data-slot=input-group-control]:focus-visible]:ring-0 dark:border-[#272B2C] dark:bg-[#121614] dark:has-[[data-slot=input-group-control]:focus-visible]:border-[#758A7F]",
  inputControl: "h-[35px] min-w-0 px-3.5 text-[14px] text-foreground placeholder:text-muted-foreground",
  previous: cn(STAGE_SURVEY_QUIET_ACTION, "text-muted-foreground"),
  next: cn(STAGE_SURVEY_QUIET_ACTION, "font-semibold text-foreground"),
  send: cn("h-7 shrink-0 px-2.5 text-[13px]", STAGE_SECONDARY_BUTTON),
  sendVariant: "outline",
};
