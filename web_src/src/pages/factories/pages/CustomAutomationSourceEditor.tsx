import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { useId, useState } from "react";
import { useCustomAutomationEditorAgent } from "@/hooks/useCustomAutomationEditorAgent";
import { useFactoryCustomAutomation } from "@/hooks/useFactoryCustomAutomationData";
import type { useCustomAutomationSourceDraft } from "@/hooks/useCustomAutomationSourceDraft";
import { useSelectableLLMModels } from "@/hooks/useSelectableLLMModels";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { useFactoriesLayout } from "../layout/factoriesLayoutContext";
import {
  RUN_LIMIT_ERROR,
  validAutomationRunLimit,
  type CustomAutomationColumn,
  type CustomAutomationTrigger,
} from "../lib/customAutomation";
import {
  automationDefinitionCanvas,
  automationTimeout,
  automationDefinitionSteps,
  automationDefinitionTriggers,
  type AutomationDefinition,
} from "../lib/customAutomationDefinition";
import { hostedModelForYaml, type AutomationHostedModels } from "../lib/customAutomationHostedModels";
import { CustomAutomationSetupFooter, CustomAutomationSetupForm } from "./CustomAutomationSetupForm";
import type { PlanningReviewDraft, PlanningReviewStep } from "./planningReviewMockup";

export function CustomAutomationSourceEditor({
  model,
  automationId,
  stage,
  saving,
  deleting,
  error,
  onSave,
  onDelete,
  onClose,
}: {
  model: ReturnType<typeof useCustomAutomationSourceDraft>;
  automationId?: string;
  stage: CustomAutomationColumn;
  saving: boolean;
  deleting: boolean;
  error: string;
  onSave: () => void;
  onDelete?: () => void;
  onClose: () => void;
}) {
  const { organizationId, factoryId, routeSegment, factory } = useFactoriesLayout();
  const yamlId = useId();
  const definition = model.definition;
  const live = useFactoryCustomAutomation(organizationId, factoryId, automationId);
  const { agent, customProvider, ready } = useCustomAutomationEditorAgent(
    organizationId,
    factory?.onboarding,
    automationId,
    live.isFetchedAfterMount && !live.isError ? live.data?.settings?.agent : undefined,
  );
  const [formTriggers, setFormTriggers] = useState<CustomAutomationTrigger[]>();
  const [saveError, setSaveError] = useState("");

  const isHosted = agent?.component === "runnerSuperPlane";
  const { data: hostedModels } = useSelectableLLMModels(organizationId, {
    factoryId,
    sources: ["hosted"],
    enabled: isHosted && !model.isYamlOpen,
  });
  const hosted = isHosted ? { models: hostedModels ?? [], savedKey: agent.model } : undefined;

  const save = () => {
    if (definition?.triggers.length === 0) {
      setSaveError("Add at least one trigger.");
      return;
    }
    if (definition?.max_simultaneous_runs !== undefined && !validAutomationRunLimit(definition.max_simultaneous_runs)) {
      setSaveError(RUN_LIMIT_ERROR);
      return;
    }
    setSaveError("");
    onSave();
  };
  const form = { saving, deleting, onSave: save, onDelete, onClose };
  const editYaml = (source: string) => {
    setFormTriggers(undefined);
    setSaveError("");
    model.editYaml(source);
  };
  if (model.isYamlOpen || !definition) {
    return (
      <CustomAutomationYamlPanel
        {...form}
        yamlId={yamlId}
        source={model.source}
        problem={model.problem}
        saveError={saveError}
        error={error}
        onEdit={editYaml}
      />
    );
  }

  const visual = automationDefinitionCanvas(definition, agent, customProvider, hosted);
  const triggers = formTriggers ?? visual.triggers;

  const editTriggers = (next: CustomAutomationTrigger[]) => {
    setFormTriggers(next);
    const original = new Map(triggers.map((trigger, index) => [trigger.id, definition.triggers[index]!]));
    model.editCanvas({ triggers: automationDefinitionTriggers(next, stage, original) });
  };
  return (
    <CustomAutomationSetupForm
      {...form}
      {...visual}
      triggers={triggers}
      showModel={ready}
      organizationId={organizationId}
      factoryId={factoryId}
      factoryKey={routeSegment}
      columnKey={stage}
      asCode
      error={saveError || error}
      onNameChange={(name) => model.editCanvas({ name })}
      onIconChange={(icon) => model.editCanvas({ icon })}
      onTriggersChange={editTriggers}
      onDraftChange={(next) => model.editCanvas(settingsEdit(visual.draft, next, definition, hosted))}
    />
  );
}

function CustomAutomationYamlPanel({
  yamlId,
  source,
  problem,
  saveError,
  error,
  saving,
  deleting,
  onEdit,
  onSave,
  onDelete,
  onClose,
}: {
  yamlId: string;
  source: string;
  problem: string;
  saveError: string;
  error: string;
  saving: boolean;
  deleting: boolean;
  onEdit: (source: string) => void;
  onSave: () => void;
  onDelete?: () => void;
  onClose: () => void;
}) {
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  return (
    <>
      <div className="flex min-h-0 flex-1 flex-col gap-2 p-5">
        <Label htmlFor={yamlId}>Automation YAML</Label>
        <Textarea
          id={yamlId}
          value={source}
          onChange={(event) => {
            if (configurationReadOnly) return;
            onEdit(event.target.value);
          }}
          readOnly={configurationReadOnly || saving || deleting}
          spellCheck={false}
          data-global-shortcuts="ignore"
          className="min-h-0 flex-1 resize-none font-mono"
        />
      </div>
      <CustomAutomationSetupFooter
        saving={saving}
        deleting={deleting}
        onSave={onSave}
        onDelete={onDelete}
        onClose={onClose}
        error={saveError || error || problem}
      />
    </>
  );
}

function settingsEdit(
  previous: PlanningReviewDraft,
  next: PlanningReviewDraft,
  definition: AutomationDefinition,
  hosted?: AutomationHostedModels,
): Partial<AutomationDefinition> {
  const before = previous.components[0]?.configuration;
  const after = next.components[0]?.configuration;
  if (!before || !after) return {};
  const patch: Partial<AutomationDefinition> = {};
  const limit = next.components[0]?.concurrency.max;
  if (limit !== previous.components[0]?.concurrency.max) {
    patch.max_simultaneous_runs = limit ? Number(limit) : undefined;
  }
  if (after.machineType !== before.machineType && typeof after.machineType === "string") {
    patch.fleet = after.machineType;
  }
  const agent = { ...definition.agent };
  let agentChanged = false;
  if (after.steps !== before.steps && Array.isArray(after.steps)) {
    patch.steps = automationDefinitionSteps(after.steps as PlanningReviewStep[]);
  }
  if (
    after.executionTimeoutSeconds !== before.executionTimeoutSeconds &&
    typeof after.executionTimeoutSeconds === "number"
  ) {
    const timeout = automationTimeout(after.executionTimeoutSeconds);
    if (definition.timeout !== undefined || definition.agent?.timeout === undefined) patch.timeout = timeout;
    if (definition.agent?.timeout !== undefined) {
      agent.timeout = timeout;
      agentChanged = true;
    }
  }
  if (after.skipSetupCommands !== before.skipSetupCommands) {
    agent.skip_setup_commands = after.skipSetupCommands === true;
    agentChanged = true;
  }
  if (after.skipRepositoryCheckout !== before.skipRepositoryCheckout) {
    agent.skip_repository_checkout = after.skipRepositoryCheckout === true;
    agentChanged = true;
  }
  if (after.model !== before.model) {
    const model = hostedModelForYaml(after.model, hosted);
    agent.model = model;
    agentChanged = true;
  }
  if (agentChanged) patch.agent = Object.values(agent).some((value) => value !== undefined) ? agent : undefined;
  return patch;
}
