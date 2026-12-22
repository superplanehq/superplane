/** Classes for the planning survey form, so another surface can restyle it without new branches. */
export type SurveyFormStyle = {
  wrapper: string;
  card: string;
  counter: string;
  question: string;
  questionIcon: boolean;
  options: string;
  option: string;
  optionIdle: string;
  optionSelected: string;
  optionLabel: string;
  badge: string;
  input: string;
  inputControl: string;
  previous: string;
  next: string;
  send: string;
  sendVariant: "default" | "outline";
};

export const DEFAULT_SURVEY_STYLE: SurveyFormStyle = {
  wrapper: "sp-survey-enter mt-3 mb-1",
  card: "rounded-xl border bg-card p-3.5 shadow-xs",
  counter: "text-xs font-medium text-muted-foreground",
  question: "flex items-start gap-2 text-sm font-semibold text-foreground",
  questionIcon: true,
  options: "mt-3 divide-y divide-border/70 overflow-hidden rounded-lg border border-border",
  option:
    "h-auto min-h-10 w-full justify-between gap-2 whitespace-normal rounded-none px-3 py-2 text-left text-sm font-normal shadow-none",
  optionIdle: "bg-background text-foreground hover:bg-muted/50",
  optionSelected: "bg-muted/70 text-foreground hover:bg-muted/70",
  optionLabel: "flex min-w-0 items-center gap-2.5",
  badge:
    "flex size-6 shrink-0 items-center justify-center rounded-full bg-foreground/10 text-[13px] font-bold text-foreground",
  input: "h-10 rounded-lg border-border bg-background shadow-none dark:bg-background",
  inputControl: "h-10 min-w-0 px-3 text-sm text-foreground placeholder:text-muted-foreground",
  previous: "h-8 text-sm text-foreground/75",
  next: "h-8 text-sm text-foreground/75",
  send: "h-8 shrink-0 text-sm",
  sendVariant: "default",
};
