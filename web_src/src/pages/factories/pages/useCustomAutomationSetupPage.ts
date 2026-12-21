import {
  useCreateFactoryCustomAutomation,
  useFactoryCustomAutomation,
  useUpdateFactoryCustomAutomation,
} from "@/hooks/useFactoryCustomAutomationData";
import { getApiErrorMessage } from "@/lib/errors";
import { MODEL_SOURCE_UNAVAILABLE } from "@/lib/subscriptionAssignment";
import { useCustomAutomationEditorAgent } from "@/hooks/useCustomAutomationEditorAgent";
import { useEffect, useMemo, useState, type Dispatch, type SetStateAction } from "react";

import type {
  FactoriesFactory,
  FactoriesFactoryAppTemplateAgent,
  FactoriesFactoryCustomAutomation,
} from "@/api-client";
import {
  customAutomationColumn,
  customAutomationCredentials,
  customAutomationDraft,
  validAutomationRunLimit,
  RUN_LIMIT_ERROR,
  customAutomationSettingsForTriggers,
  customAutomationTriggers,
  DEFAULT_CUSTOM_AUTOMATION_ICON,
  newCustomAutomationTrigger,
  type CustomAutomationColumn,
  type CustomAutomationTrigger,
} from "../lib/customAutomation";
import type { PlanningReviewDraft, PlanningReviewStep } from "./planningReviewMockup";

export function useCustomAutomationSetupPage(args: {
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  factory?: FactoriesFactory;
  automationId?: string;
  expectedLiveVersionId?: string;
  columnKey?: CustomAutomationColumn;
}) {
  const described = useFactoryCustomAutomation(args.organizationId, args.factoryId, args.automationId);
  const create = useCreateFactoryCustomAutomation(args.organizationId, args.factoryId);
  const update = useUpdateFactoryCustomAutomation(args.organizationId, args.factoryId, args.automationId ?? "");
  const [name, setName] = useState("Custom automation");
  const [triggers, setTriggers] = useState<CustomAutomationTrigger[]>(() => [
    defaultCustomAutomationTrigger(args.columnKey),
  ]);
  const [icon, setIcon] = useState(DEFAULT_CUSTOM_AUTOMATION_ICON);
  const [edited, setDraft] = useState<PlanningReviewDraft>(() => customAutomationDraft({ settings: {} }));
  const [saveError, setSaveError] = useState("");
  const [dirty, setDirty] = useState(false);
  const [baseline, setBaseline] = useState<FactoriesFactoryCustomAutomation>();
  const automation = described.data;
  const editorAutomation = baseline ?? automation;
  const conflictMessage = automationDraftConflict(dirty, baseline, automation);
  const { agent, customProvider, ready, blockedAccess } = useCustomAutomationEditorAgent(
    args.organizationId,
    args.factory?.onboarding,
    args.automationId,
    editorAutomation?.settings?.agent,
  );
  const draft = useMemo(() => withAgent(edited, agent, customProvider), [edited, agent, customProvider]);
  const columnKey = customAutomationColumn(editorAutomation?.automation?.columnKey ?? args.columnKey);

  useEffect(() => {
    if (args.automationId) {
      return;
    }
    setName("Custom automation");
    setTriggers([defaultCustomAutomationTrigger(args.columnKey)]);
    setIcon(DEFAULT_CUSTOM_AUTOMATION_ICON);
    setDraft(customAutomationDraft({ settings: {} }));
    setSaveError("");
    setDirty(false);
    setBaseline(undefined);
  }, [args.automationId, args.columnKey]);

  useEffect(() => {
    if (!automation || dirty) {
      return;
    }
    const savedTriggers = customAutomationTriggers(automation);
    setName(automation.automation?.name?.trim() || "Custom automation");
    setTriggers(savedTriggers);
    setIcon(automation.settings?.icon?.trim() || DEFAULT_CUSTOM_AUTOMATION_ICON);
    setDraft(customAutomationDraft(automation));
    setBaseline(automation);
  }, [automation, dirty]);

  const validationError = useMemo(() => validateDraft(name, draft), [draft, name]);

  const save = async () => {
    if (blockedAccess) return false;
    if (conflictMessage) {
      setSaveError(conflictMessage);
      return false;
    }
    const triggerError = validateTriggers(triggers);
    if (triggerError) {
      setSaveError(triggerError);
      return false;
    }
    if (validationError) {
      setSaveError(validationError);
      return;
    }
    setSaveError("");
    const settings = customAutomationSettingsForTriggers(triggers, draft, icon);
    if (draft.components[0]?.concurrency.max === (editorAutomation?.settings?.maxSimultaneousRuns?.toString() ?? "")) {
      delete settings.maxSimultaneousRuns;
    }
    const input = { name: name.trim(), settings };
    try {
      if (args.automationId) {
        await update.mutateAsync({ ...input, expectedLiveVersionId: args.expectedLiveVersionId });
      } else {
        await create.mutateAsync({ ...input, columnKey });
      }
      return true;
    } catch (error) {
      setSaveError(getApiErrorMessage(error, saveFallback(Boolean(args.automationId))));
      return false;
    }
  };

  function edit<T>(setter: Dispatch<SetStateAction<T>>) {
    return (value: SetStateAction<T>) => {
      setDirty(true);
      setter(value);
    };
  }

  return {
    columnKey,
    described,
    showModel: ready,
    accessMessage: blockedAccess?.message,
    name,
    setName: edit(setName),
    triggers,
    setTriggers: edit(setTriggers),
    icon,
    setIcon: edit(setIcon),
    draft,
    setDraft: edit(setDraft),
    saveError: blockedAccess?.enabled === false ? MODEL_SOURCE_UNAVAILABLE : saveError || conflictMessage,
    saving: create.isPending || update.isPending,
    save,
  };
}

function automationDraftConflict(
  dirty: boolean,
  baseline: FactoriesFactoryCustomAutomation | undefined,
  current: FactoriesFactoryCustomAutomation | undefined,
): string {
  if (dirty && baseline && JSON.stringify(current) !== JSON.stringify(baseline)) {
    return "This automation changed. Your draft is kept. Reopen the automation before saving.";
  }
  return "";
}

function withAgent(
  draft: PlanningReviewDraft,
  agent: FactoriesFactoryAppTemplateAgent | undefined,
  customProvider: boolean,
) {
  return {
    ...draft,
    components: draft.components.map((component) => ({
      ...component,
      component: agent?.component,
      configuration: {
        ...component.configuration,
        credentials: customAutomationCredentials(agent),
        llmProvider: customProvider ? "custom" : undefined,
      },
    })),
  };
}

function defaultCustomAutomationTrigger(column: CustomAutomationColumn | undefined): CustomAutomationTrigger {
  return newCustomAutomationTrigger(column && column !== "verify" ? "automatic" : "manual");
}

function saveFallback(editing: boolean): string {
  return editing
    ? "SuperPlane could not save the automation. Try again."
    : "SuperPlane could not create the automation. Try again.";
}

function validateDraft(name: string, draft: PlanningReviewDraft): string {
  if (!name.trim()) {
    return "Enter an automation name.";
  }
  const limit = draft.components[0]?.concurrency.max;
  if (limit && !validAutomationRunLimit(Number(limit))) return RUN_LIMIT_ERROR;
  const rawSteps = draft.components[0]?.configuration.steps;
  const steps = Array.isArray(rawSteps) ? (rawSteps as PlanningReviewStep[]) : [];
  if (steps.length === 0) {
    return "Add at least one automation step.";
  }
  const invalid = steps.find(
    (step) => !step.name.trim() || (step.type === "prompt" ? !step.prompt?.trim() : !step.command?.trim()),
  );
  return invalid ? "Add a name and content to each automation step." : "";
}

function validateTriggers(activeTriggers: CustomAutomationTrigger[]): string {
  if (activeTriggers.length === 0) {
    return "Add at least one trigger.";
  }
  const invalidSchedule = activeTriggers.some(
    (trigger) =>
      trigger.mode === "scheduled" &&
      (!trigger.schedule.cronExpression.trim() ||
        !Number.isFinite(trigger.schedule.utcOffset) ||
        trigger.schedule.utcOffset < -12 ||
        trigger.schedule.utcOffset > 14),
  );
  if (invalidSchedule) {
    return "Enter a cron expression and choose a timezone.";
  }
  if (activeTriggers.some((trigger) => trigger.mode === "webhook" && !trigger.webhookId)) {
    return "Select a webhook for each webhook trigger.";
  }
  return "";
}
