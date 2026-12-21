import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { Code, GripVertical, MessageSquareText, Plus, Terminal, Trash2, Zap } from "lucide-react";
import type { MouseEvent, MutableRefObject, ReactNode } from "react";
import { FactoryConfigurationReadOnlyFields } from "../components/FactoryConfigurationNotice";

import {
  customAutomationTriggerContexts,
  type CustomAutomationColumn,
  type CustomAutomationTrigger,
} from "../lib/customAutomation";
import { mergeCheckPromptBody } from "./mergeConfidenceSteps";
import type { PlanningReviewStep, PlanningReviewStepKind } from "./planningReviewMockup";
import { useCustomAutomationStageLabel } from "./useCustomAutomationStageLabel";

export function AutomationFlow({
  columnKey = "verify",
  asCode = false,
  triggers,
  steps,
  selectedStep,
  onSelectTrigger,
  onSelectStep,
  onStartDrag,
  rowRefs,
  onRemoveStep,
  onAddStep,
}: {
  columnKey?: CustomAutomationColumn;
  asCode?: boolean;
  triggers: CustomAutomationTrigger[];
  steps: PlanningReviewStep[];
  selectedStep: number | null;
  onSelectTrigger: () => void;
  onSelectStep: (index: number) => void;
  onStartDrag: (event: MouseEvent, index: number) => void;
  rowRefs: MutableRefObject<Array<HTMLDivElement | null>>;
  onRemoveStep: (index: number) => void;
  onAddStep: () => void;
}) {
  const stageLabel = useCustomAutomationStageLabel(columnKey);
  return (
    <aside className="relative min-h-0 w-[42%] shrink-0 overflow-y-auto border-r border-border bg-muted/20">
      <div className="absolute inset-0 bg-[radial-gradient(circle,var(--border)_1px,transparent_1px)] [background-size:18px_18px] opacity-50" />
      <div className="relative mx-auto flex w-full max-w-lg flex-col items-center px-8 py-10">
        <FlowCard selected={selectedStep === null} onClick={onSelectTrigger}>
          <FlowBadge kind="trigger" />
          <p className="mt-3 text-sm font-semibold text-foreground">
            {sidebarTriggerTitle(triggers, columnKey, stageLabel)}
          </p>
          <p className="mt-1 text-xs text-muted-foreground">
            {sidebarTriggerDescription(triggers, columnKey, stageLabel)}
          </p>
        </FlowCard>
        {steps.map((step, index) => (
          <div
            className="flex w-full flex-col items-center"
            key={index}
            data-testid="custom-automation-step-row"
            ref={(element) => {
              rowRefs.current[index] = element;
            }}
          >
            <FlowConnector />
            <FlowCard
              selected={selectedStep === index}
              onClick={() => onSelectStep(index)}
              actions={
                <StepCardActions
                  label={step.name || `Step ${index + 1}`}
                  stepCount={steps.length}
                  onStartDrag={(event) => onStartDrag(event, index)}
                  onRemove={() => onRemoveStep(index)}
                />
              }
            >
              <FlowBadge kind={step.type} />
              <p className="mt-3 truncate text-sm font-semibold text-foreground">{step.name || `Step ${index + 1}`}</p>
              <p className="mt-1 truncate text-xs text-muted-foreground">
                {step.type === "prompt"
                  ? asCode
                    ? step.prompt
                    : mergeCheckPromptBody(step.prompt)
                  : step.command || "No commands yet."}
              </p>
            </FlowCard>
          </div>
        ))}
        <FlowConnector />
        <FactoryConfigurationReadOnlyFields className="flex">
          <Button type="button" variant="outline" size="sm" className="gap-1.5 bg-background" onClick={onAddStep}>
            <Plus className="size-3.5" aria-hidden />
            Add step
          </Button>
        </FactoryConfigurationReadOnlyFields>
      </div>
    </aside>
  );
}

export function FlowBadge({ kind }: { kind: PlanningReviewStepKind | "trigger" }) {
  const Icon =
    kind === "trigger" ? Zap : kind === "prompt" ? MessageSquareText : kind === "javascript" ? Code : Terminal;
  const label =
    kind === "trigger" ? "Trigger" : kind === "prompt" ? "Prompt" : kind === "javascript" ? "JavaScript" : "Bash";
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-[11px] font-medium",
        kind === "trigger" && "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-400",
        kind === "prompt" && "border-violet-500/30 bg-violet-500/10 text-violet-700 dark:text-violet-400",
        kind === "javascript" && "border-blue-500/30 bg-blue-500/10 text-blue-700 dark:text-blue-400",
        kind === "bash" && "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
      )}
    >
      <Icon className="size-3" aria-hidden />
      {label}
    </span>
  );
}

function FlowCard({
  selected,
  onClick,
  actions,
  children,
}: {
  selected: boolean;
  onClick: () => void;
  actions?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="group/flow-card relative w-full">
      <button
        type="button"
        onClick={onClick}
        aria-pressed={selected}
        className={cn(
          "w-full rounded-xl border bg-card px-4 py-4 text-left shadow-sm transition-colors hover:border-foreground/30",
          selected ? "border-primary ring-2 ring-primary/15" : "border-border",
        )}
      >
        {children}
      </button>
      {actions ? (
        <div className="absolute top-3 right-3 flex items-center opacity-0 transition-opacity group-focus-within/flow-card:opacity-100 group-hover/flow-card:opacity-100">
          {actions}
        </div>
      ) : null}
    </div>
  );
}

function StepCardActions({
  label,
  stepCount,
  onStartDrag,
  onRemove,
}: {
  label: string;
  stepCount: number;
  onStartDrag: (event: MouseEvent) => void;
  onRemove: () => void;
}) {
  return (
    <FactoryConfigurationReadOnlyFields className="flex items-center">
      {stepCount > 1 ? (
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          className="size-6 cursor-grab text-muted-foreground/60 hover:bg-muted hover:text-foreground active:cursor-grabbing"
          aria-label={`Reorder ${label}`}
          onMouseDown={onStartDrag}
          onClick={(event) => event.stopPropagation()}
        >
          <GripVertical className="size-3.5" aria-hidden />
        </Button>
      ) : null}
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        className="size-6 text-muted-foreground/60 hover:bg-destructive/10 hover:text-destructive"
        aria-label="Remove step"
        onClick={onRemove}
      >
        <Trash2 className="size-3.5" aria-hidden />
      </Button>
    </FactoryConfigurationReadOnlyFields>
  );
}

function sidebarTriggerTitle(
  triggers: CustomAutomationTrigger[],
  columnKey: CustomAutomationColumn,
  stageLabel: string,
): string {
  const trigger = triggers[0];
  if (!trigger || triggers.length > 1) {
    return "Triggers";
  }
  return triggerTitle(trigger.mode, columnKey, stageLabel);
}

function sidebarTriggerDescription(
  triggers: CustomAutomationTrigger[],
  columnKey: CustomAutomationColumn,
  stageLabel: string,
): string {
  const trigger = triggers[0];
  if (!trigger) {
    return "Add a trigger.";
  }
  if (triggers.length === 1) {
    return triggerDescription(trigger, columnKey, stageLabel);
  }
  const titles = triggers.map((item) => triggerTitle(item.mode, columnKey, stageLabel));
  const titlesRepeat = new Set(titles).size !== titles.length;
  return triggers
    .map((item, index) =>
      titlesRepeat && item.mode === "scheduled" && item.schedule.cronExpression
        ? item.schedule.cronExpression
        : titles[index],
    )
    .join(", ");
}

function triggerTitle(
  mode: CustomAutomationTrigger["mode"],
  columnKey: CustomAutomationColumn,
  stageLabel: string,
): string {
  if (mode === "scheduled") return "Schedule";
  if (mode === "webhook") return "Webhook";
  if (mode === "pr_opened") return "On PR opened";
  if (mode === "pr_updated") return "Every pull request commit";
  if (mode === "leave") return `When a task leaves ${stageLabel}`;
  if (mode === "automatic") {
    return columnKey === "verify" ? "Every pull request commit" : `When a task enters ${stageLabel}`;
  }
  return "Manual";
}

function triggerDescription(
  trigger: CustomAutomationTrigger,
  columnKey: CustomAutomationColumn,
  stageLabel: string,
): string {
  const { mode } = trigger;
  if (mode === "scheduled") {
    return columnKey === "backlog" ? "Run automation on a schedule." : "Runs on the repository default branch.";
  }
  if (mode === "webhook") return "Runs when a webhook receives a request.";
  if (mode === "pr_opened") return "Starts a workspace run when a pull request opens.";
  if (mode === "pr_updated") return `Runs for new commits when the task is in ${stageLabel}.`;
  if (mode === "leave") {
    return `Runs when a task leaves ${stageLabel}.`;
  }
  if (mode === "automatic") {
    return columnKey === "verify"
      ? "Runs for every new pull request commit."
      : `Runs when a task enters ${stageLabel}.`;
  }
  const contexts = customAutomationTriggerContexts(trigger);
  if (contexts.length === 2) return "Runs when you start it from a task or the board.";
  return contexts.includes("task") ? "Runs when you start it from a task." : "Runs when you start it from the board.";
}

function FlowConnector() {
  return (
    <div className="flex h-8 w-6 items-center justify-center" aria-hidden>
      <span className="h-full w-0.5 bg-foreground/30" />
    </div>
  );
}
