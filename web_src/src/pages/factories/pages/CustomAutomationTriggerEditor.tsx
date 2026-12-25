import { CursorTriggerOwnerNotice } from "./CursorTriggerOwnerNotice";
import { FactoryConfigurationReadOnlyFields } from "../components/FactoryConfigurationNotice";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { cn, resolveIcon } from "@/lib/utils";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/ui/dropdownMenu";
import { Checkbox } from "@/components/ui/checkbox";
import {
  AlarmClock,
  ChevronDown,
  GitCommitHorizontal,
  GitPullRequest,
  LogOut,
  MousePointerClick,
  Plus,
  Trash2,
  Webhook,
} from "lucide-react";
import { useId, useState } from "react";
import { CustomAutomationPROpenedFields } from "./CustomAutomationPROpenedFields";

import {
  AUTOMATION_ICONS,
  customAutomationColumnLabel,
  customAutomationTriggerContexts,
  supportsBoardManual,
  newCustomAutomationTrigger,
  type CustomAutomationColumn,
  type CustomAutomationMode,
  type CustomAutomationTrigger,
  type CustomAutomationRunContext,
} from "../lib/customAutomation";
import { CustomAutomationScheduleFields } from "./CustomAutomationScheduleFields";
import { CustomAutomationWebhookFields } from "./CustomAutomationWebhookFields";
import { PlanningReviewForm } from "./PlanningReviewForm";
import type { PlanningReviewDraft } from "./planningReviewMockup";
import { useCustomAutomationStageLabel } from "./useCustomAutomationStageLabel";

type TriggerEditorProps = {
  showModel?: boolean;
  columnKey: CustomAutomationColumn;
  name: string;
  icon: string;
  triggers: CustomAutomationTrigger[];
  repositories: string[] | undefined;
  repositoryMessage: string;
  onTriggersChange: (triggers: CustomAutomationTrigger[]) => void;
  draft: PlanningReviewDraft;
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  onNameChange: (name: string) => void;
  onIconChange: (icon: string) => void;
  onDraftChange: (draft: PlanningReviewDraft) => void;
};

export function TriggerEditor({
  columnKey,
  showModel = true,
  name,
  icon,
  triggers,
  repositories,
  repositoryMessage,
  onTriggersChange,
  draft,
  organizationId,
  factoryId,
  factoryKey,
  onNameChange,
  onIconChange,
  onDraftChange,
}: TriggerEditorProps) {
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const triggerModes = availableTriggerModes(columnKey);
  const updateTrigger = (id: string, next: CustomAutomationTrigger) => {
    onTriggersChange(triggers.map((trigger) => (trigger.id === id ? next : trigger)));
  };
  const addTrigger = (mode: CustomAutomationMode) => {
    const trigger = newCustomAutomationTrigger(mode);
    onTriggersChange([...triggers, trigger]);
    setExpandedId(repeatableTriggerMode(mode) ? trigger.id : null);
  };
  return (
    <div className="mx-auto flex w-full max-w-3xl flex-col gap-10 px-8 py-10">
      <section className="flex flex-col gap-8">
        <h3 className="text-base font-semibold text-foreground">Automation</h3>
        <FactoryConfigurationReadOnlyFields className="flex flex-col gap-2">
          <Label htmlFor="automation-name">Automation name</Label>
          <div className="flex items-center gap-2">
            <AutomationIconPicker icon={icon} onChange={onIconChange} />
            <Input
              id="automation-name"
              value={name}
              onChange={(event) => onNameChange(event.target.value)}
              placeholder="Automation name"
              className="min-w-0 flex-1 shadow-none"
            />
          </div>
        </FactoryConfigurationReadOnlyFields>
      </section>
      <section className="flex flex-col gap-4">
        <div className="flex flex-col gap-1.5">
          <h3 className="text-base font-semibold text-foreground">Triggers</h3>
        </div>
        {draft.components[0]?.component === "runnerCursor" &&
          triggers.some((trigger) => customAutomationTriggerContexts(trigger).includes("workspace")) && (
            <CursorTriggerOwnerNotice organizationId={organizationId} factoryId={factoryId} />
          )}
        {triggers.map((trigger) => (
          <TriggerCard
            key={trigger.id}
            columnKey={columnKey}
            trigger={trigger}
            triggers={triggers}
            expanded={expandedId === trigger.id}
            onToggle={() => setExpandedId(expandedId === trigger.id ? null : trigger.id)}
            onRemove={() => {
              if (expandedId === trigger.id) {
                setExpandedId(null);
              }
              onTriggersChange(triggers.filter((item) => item.id !== trigger.id));
            }}
            onScheduleChange={(schedule) => updateTrigger(trigger.id, { ...trigger, schedule })}
            onWebhookChange={(webhookId) => updateTrigger(trigger.id, { ...trigger, webhookId })}
            repositories={repositories}
            repositoryMessage={repositoryMessage}
            onPROpenedChange={(patch) => updateTrigger(trigger.id, { ...trigger, ...patch })}
            onContextsChange={(runContext) => updateTrigger(trigger.id, { ...trigger, runContext })}
            organizationId={organizationId}
            factoryId={factoryId}
            factoryKey={factoryKey}
          />
        ))}
        <FactoryConfigurationReadOnlyFields>
          <AddTriggerMenu modes={triggerModes} triggers={triggers} columnKey={columnKey} onAdd={addTrigger} />
        </FactoryConfigurationReadOnlyFields>
      </section>
      <section className="flex flex-col gap-8">
        <h3 className="text-base font-semibold text-foreground">Agent</h3>
        <FactoryConfigurationReadOnlyFields>
          <PlanningReviewForm
            draft={draft}
            onChange={onDraftChange}
            organizationId={organizationId}
            factoryId={factoryId}
            factoryKey={factoryKey}
            appearance="fields"
            view="implementation"
            showResources={false}
            showSteps={false}
            modelOnly
            applyModelDefault={false}
            showModel={showModel}
            modelDescription="The model used for this automation."
          />
        </FactoryConfigurationReadOnlyFields>
      </section>
    </div>
  );
}

function AddTriggerMenu({
  modes,
  triggers,
  columnKey,
  onAdd,
}: {
  modes: CustomAutomationMode[];
  triggers: CustomAutomationTrigger[];
  columnKey: CustomAutomationColumn;
  onAdd: (mode: CustomAutomationMode) => void;
}) {
  if (modes.length === 0) return null;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button type="button" variant="outline" size="sm" className="w-fit gap-1.5">
          <Plus className="size-3.5" aria-hidden />
          Add trigger
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="min-w-72">
        {modes.map((mode) => (
          <DropdownMenuItem
            key={mode}
            className="py-2.5"
            disabled={hasNonRepeatableTrigger(mode, columnKey, triggers)}
            onSelect={() => onAdd(mode)}
          >
            <TriggerOption mode={mode} columnKey={columnKey} />
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function TriggerCard({
  columnKey,
  trigger,
  triggers,
  expanded,
  onToggle,
  onRemove,
  onScheduleChange,
  onWebhookChange,
  repositories,
  repositoryMessage,
  onPROpenedChange,
  onContextsChange,
  organizationId,
  factoryId,
  factoryKey,
}: {
  columnKey: CustomAutomationColumn;
  trigger: CustomAutomationTrigger;
  triggers: CustomAutomationTrigger[];
  expanded: boolean;
  onToggle: () => void;
  onRemove: () => void;
  onScheduleChange: (schedule: CustomAutomationTrigger["schedule"]) => void;
  onWebhookChange: (webhookId: string) => void;
  repositories: string[] | undefined;
  repositoryMessage: string;
  onPROpenedChange: (patch: Partial<CustomAutomationTrigger>) => void;
  onContextsChange: (contexts: CustomAutomationRunContext[]) => void;
  organizationId: string;
  factoryId: string;
  factoryKey: string;
}) {
  const configurable = repeatableTriggerMode(trigger.mode);
  const stageLabel = useCustomAutomationStageLabel(columnKey);
  return (
    <div className="rounded-lg border border-border bg-background">
      <div className="flex items-center gap-1 pr-2">
        {configurable ? (
          <Button
            type="button"
            variant="ghost"
            className="h-auto min-w-0 flex-1 justify-start gap-2 px-3 py-2.5 text-left font-normal"
            aria-expanded={expanded}
            onClick={onToggle}
          >
            <TriggerOption mode={trigger.mode} columnKey={columnKey} />
            <ChevronDown
              className={cn("ml-auto size-4 shrink-0 text-muted-foreground", !expanded && "-rotate-90")}
              aria-hidden
            />
          </Button>
        ) : (
          <div className="min-w-0 flex-1 px-3 py-2.5">
            <TriggerOption mode={trigger.mode} columnKey={columnKey} />
          </div>
        )}
        <FactoryConfigurationReadOnlyFields>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="text-muted-foreground hover:text-destructive"
            aria-label={removeTriggerLabel(triggers, trigger, columnKey, stageLabel)}
            onClick={onRemove}
          >
            <Trash2 className="size-4" aria-hidden />
          </Button>
        </FactoryConfigurationReadOnlyFields>
      </div>
      {trigger.mode === "manual" ? (
        <FactoryConfigurationReadOnlyFields>
          <ManualTriggerContexts trigger={trigger} columnKey={columnKey} onChange={onContextsChange} />
        </FactoryConfigurationReadOnlyFields>
      ) : null}
      {trigger.mode === "pr_opened" ? (
        <CustomAutomationPROpenedFields
          trigger={trigger}
          repositories={repositories}
          repositoryMessage={repositoryMessage}
          onChange={onPROpenedChange}
        />
      ) : null}
      {configurable && expanded ? (
        <FactoryConfigurationReadOnlyFields className="border-t border-border px-4 py-4">
          {trigger.mode === "webhook" ? (
            <CustomAutomationWebhookFields
              idPrefix={trigger.id}
              organizationId={organizationId}
              factoryId={factoryId}
              factoryKey={factoryKey}
              helper={
                columnKey === "backlog"
                  ? "The agent gets the JSON request body and can create a task."
                  : "The agent gets the JSON request body. The run has no task."
              }
              webhookId={trigger.webhookId}
              usedWebhookIds={triggers
                .filter((item) => item.id !== trigger.id && item.mode === "webhook" && item.webhookId)
                .map((item) => item.webhookId!)}
              onChange={onWebhookChange}
            />
          ) : (
            <CustomAutomationScheduleFields
              embedded
              idPrefix={trigger.id}
              schedule={trigger.schedule}
              onChange={onScheduleChange}
            />
          )}
        </FactoryConfigurationReadOnlyFields>
      ) : null}
    </div>
  );
}

function ManualTriggerContexts({
  trigger,
  columnKey,
  onChange,
}: {
  trigger: CustomAutomationTrigger;
  columnKey: CustomAutomationColumn;
  onChange: (contexts: CustomAutomationRunContext[]) => void;
}) {
  const id = useId();
  const contexts = customAutomationTriggerContexts(trigger);
  const choices: Array<{ context: CustomAutomationRunContext; label: string }> = [
    { context: "task", label: "From a task" },
    ...(supportsBoardManual(columnKey) ? [{ context: "workspace" as const, label: "With no task" }] : []),
  ];
  return (
    <div className="flex flex-wrap gap-4 border-t border-border px-4 py-3">
      {choices.map(({ context, label }) => (
        <Label key={context} htmlFor={`${id}-${context}`} className="flex items-center gap-2 text-sm font-normal">
          <Checkbox
            id={`${id}-${context}`}
            checked={contexts.includes(context)}
            disabled={contexts.length === 1 && contexts.includes(context)}
            onChange={(event) =>
              onChange(
                event.currentTarget.checked ? [...contexts, context] : contexts.filter((value) => value !== context),
              )
            }
          />
          {label}
        </Label>
      ))}
    </div>
  );
}

function AutomationIconPicker({ icon, onChange }: { icon: string; onChange: (icon: string) => void }) {
  const [open, setOpen] = useState(false);
  const Icon = resolveIcon(icon);
  return (
    <div className="relative">
      <Button
        type="button"
        variant="outline"
        size="icon-sm"
        className="size-8 shrink-0 rounded-md border-[#e5e5e5] shadow-none dark:border-gray-600/70"
        aria-label="Choose automation icon"
        aria-expanded={open}
        onClick={() => setOpen((current) => !current)}
      >
        <Icon className="size-4 text-muted-foreground" aria-hidden />
      </Button>
      {open ? (
        <div className="absolute top-full left-0 z-30 mt-1.5 w-56 rounded-md border bg-popover p-2 text-popover-foreground shadow-sm">
          <div className="grid grid-cols-6 gap-1">
            {AUTOMATION_ICONS.map((option) => {
              const OptionIcon = resolveIcon(option);
              const selected = option === icon;
              return (
                <Button
                  key={option}
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  className={cn(
                    "size-7 text-muted-foreground hover:text-foreground",
                    selected && "bg-muted text-foreground",
                  )}
                  aria-label={option.replace(/-/g, " ")}
                  aria-pressed={selected}
                  onClick={() => {
                    onChange(option);
                    setOpen(false);
                  }}
                >
                  <OptionIcon className="size-3.5" aria-hidden />
                </Button>
              );
            })}
          </div>
        </div>
      ) : null}
    </div>
  );
}

function availableTriggerModes(columnKey: CustomAutomationColumn): CustomAutomationMode[] {
  if (columnKey.startsWith("custom-")) return ["manual", "automatic", "pr_opened", "pr_updated", "webhook"];
  if (columnKey === "verify") return ["manual", "pr_opened", "automatic", "leave", "scheduled", "webhook"];
  return ["manual", "automatic", "pr_opened", "pr_updated", "leave", "scheduled", "webhook"];
}

/** Schedules and webhooks can repeat with different settings. Event triggers cannot. */
function repeatableTriggerMode(mode: CustomAutomationMode): boolean {
  return mode === "scheduled" || mode === "webhook";
}

function hasNonRepeatableTrigger(
  mode: CustomAutomationMode,
  columnKey: CustomAutomationColumn,
  triggers: CustomAutomationTrigger[],
): boolean {
  if (repeatableTriggerMode(mode)) return false;

  // In Verify, both modes run after each new pull request commit.
  const isVerifyCommitTrigger = columnKey === "verify" && mode === "automatic";
  return triggers.some((trigger) => trigger.mode === mode || (isVerifyCommitTrigger && trigger.mode === "pr_updated"));
}

function removeTriggerLabel(
  triggers: CustomAutomationTrigger[],
  trigger: CustomAutomationTrigger,
  columnKey: CustomAutomationColumn,
  stageLabel?: string,
): string {
  const title = triggerTitle(trigger.mode, columnKey, stageLabel);
  const sameType = triggers.filter((item) => item.mode === trigger.mode);
  if (sameType.length < 2) {
    return `Remove ${title}`;
  }
  return `Remove ${title} ${sameType.findIndex((item) => item.id === trigger.id) + 1}`;
}

function triggerTitle(
  mode: CustomAutomationMode,
  columnKey: CustomAutomationColumn,
  stageLabel = customAutomationColumnLabel(columnKey),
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

const triggerOptionIcons = {
  automatic: GitCommitHorizontal,
  leave: LogOut,
  manual: MousePointerClick,
  pr_opened: GitPullRequest,
  pr_updated: GitCommitHorizontal,
  scheduled: AlarmClock,
  webhook: Webhook,
};

function TriggerOption({ mode, columnKey }: { mode: CustomAutomationMode; columnKey: CustomAutomationColumn }) {
  const automatic = mode === "automatic" || mode === "leave" || mode === "pr_opened" || mode === "pr_updated";
  const stageLabel = useCustomAutomationStageLabel(columnKey);
  const Icon = triggerOptionIcons[mode];
  return (
    <span className="flex min-w-0 items-center gap-3 text-left">
      <span
        className={cn(
          "flex size-8 shrink-0 items-center justify-center rounded-lg",
          automatic
            ? "bg-violet-500/10 text-violet-700 dark:text-violet-400"
            : "bg-amber-500/10 text-amber-700 dark:text-amber-400",
        )}
      >
        <Icon className="size-4" aria-hidden />
      </span>
      <span className="flex min-w-0 flex-col">
        <span className="text-sm font-medium text-foreground">{triggerTitle(mode, columnKey, stageLabel)}</span>
        <span className="text-xs font-normal text-muted-foreground">
          {mode === "webhook"
            ? "Runs when a webhook receives a request."
            : mode === "scheduled"
              ? columnKey === "backlog"
                ? "Run automation on a schedule."
                : "Runs on the repository default branch."
              : mode === "leave"
                ? `Runs when a task leaves ${stageLabel}.`
                : mode === "pr_opened"
                  ? "Starts a workspace run when a pull request opens."
                  : mode === "pr_updated"
                    ? `Runs for new commits when the task is in ${stageLabel}.`
                    : automatic
                      ? columnKey === "verify"
                        ? "Runs after each new commit."
                        : `Runs when a task enters ${stageLabel}.`
                      : "Choose where a person can start a run."}
        </span>
      </span>
    </span>
  );
}
