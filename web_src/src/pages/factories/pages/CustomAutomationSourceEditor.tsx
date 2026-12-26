import { CursorSubscriptionAccessContext } from "../subscriptions/subscriptionActionContext";
import { MODEL_SOURCE_UNAVAILABLE } from "@/lib/subscriptionAssignment";
import { AutomationIntegrationSettings } from "./AutomationIntegrationSettings";
import type { FactoriesFactoryOnboarding } from "@/api-client";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { useContext, useEffect, useId, useState } from "react";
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
  parseAutomationForCanvas,
  type AutomationDefinition,
} from "../lib/customAutomationDefinition";
import { automationModelForYaml, type AutomationHostedModels } from "../lib/customAutomationHostedModels";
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
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  const { organizationId, factoryId, routeSegment, factory } = useFactoriesLayout();
  const yamlId = useId();
  const definition = model.definition;
  const { agent, customProvider, ready, blockedProvider, membershipWarning } = useAutomationSourceEditorAgent({
    organizationId,
    factoryId,
    automationId,
    onboarding: factory?.onboarding,
  });
  const cursor = useContext(CursorSubscriptionAccessContext);
  const [formTriggers, setFormTriggers] = useState<CustomAutomationTrigger[]>();
  const [saveError, setSaveError] = useState("");
  const sourceProblem = (draft: AutomationDefinition) =>
    automationSourceProblem(draft, agent?.component, blockedProvider, cursor);
  const unavailableSource = definition && sourceProblem(definition);
  const hosted = useAutomationHostedModels(model, unavailableSource ? undefined : agent);

  const save = () => {
    const problem = automationSaveProblem(model, stage, sourceProblem);
    setSaveError(problem ?? "");
    if (!problem) onSave();
  };
  const form = { saving, deleting, onSave: save, onDelete, onClose };
  if (model.isYamlOpen || !definition) {
    return (
      <>
        <div className="flex min-h-0 flex-1 flex-col gap-2 p-5">
          <Label htmlFor={yamlId}>Automation YAML</Label>
          <Textarea
            id={yamlId}
            value={model.source}
            onChange={(event) => {
              if (configurationReadOnly) return;
              setFormTriggers(undefined);
              setSaveError("");
              model.editYaml(event.target.value);
            }}
            readOnly={configurationReadOnly || saving || deleting}
            spellCheck={false}
            data-global-shortcuts="ignore"
            className="min-h-0 flex-1 resize-none font-mono"
          />
        </div>
        <CustomAutomationSetupFooter {...form} error={unavailableSource || saveError || error || model.problem} />
      </>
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
      triggers={triggers.map((trigger) =>
        trigger.mode === "pr_opened" ? { ...trigger, orgMembershipWarning: membershipWarning } : trigger,
      )}
      showModel={ready && !unavailableSource}
      organizationId={organizationId}
      factoryId={factoryId}
      factoryKey={routeSegment}
      columnKey={stage}
      asCode
      integrationSettings={
        <AutomationIntegrationSettings
          organizationId={organizationId}
          value={definition.integrations}
          onChange={(integrations) => model.editCanvas({ integrations })}
        />
      }
      error={unavailableSource || saveError || error}
      onNameChange={(name) => model.editCanvas({ name })}
      onIconChange={(icon) => model.editCanvas({ icon })}
      onTriggersChange={editTriggers}
      onDraftChange={(next) => model.editCanvas(settingsEdit(visual.draft, next, definition, hosted))}
    />
  );
}

function automationSaveProblem(
  model: ReturnType<typeof useCustomAutomationSourceDraft>,
  stage: CustomAutomationColumn,
  sourceProblem: (draft: AutomationDefinition) => string | undefined,
) {
  let current = model.definition;
  if (!current) {
    try {
      current = parseAutomationForCanvas(model.source, stage);
    } catch {
      // The API validates raw YAML, including triggers the visual editor cannot represent.
      return;
    }
  }
  if (current.triggers.length === 0) return "Add at least one trigger.";
  if (current.max_simultaneous_runs !== undefined && !validAutomationRunLimit(current.max_simultaneous_runs)) {
    return RUN_LIMIT_ERROR;
  }
  return sourceProblem(current);
}

function automationSourceProblem(
  definition: AutomationDefinition,
  component: string | undefined,
  blockedProvider: "cursor" | undefined,
  cursor: React.ContextType<typeof CursorSubscriptionAccessContext>,
) {
  if (usesScriptRunner(definition)) return;
  const draft = definition.agent;
  const needsCursor = draft?.harness === "cursor" || (!draft?.credentials && blockedProvider === "cursor");
  if (needsCursor && cursor.enabled !== true) return cursor.message ?? MODEL_SOURCE_UNAVAILABLE;
  return cursorAgentProblem(draft, component);
}

// Match resolveAutomationAgent: command-only definitions can run without a model source.
function usesScriptRunner({ agent, steps }: AutomationDefinition) {
  const inheritsScriptRunner = !agent?.harness || agent.harness === "superplane";
  return inheritsScriptRunner && !agent?.credentials && !agent?.model && !steps.some((step) => step.prompt);
}

function cursorAgentProblem(agent: AutomationDefinition["agent"], component?: string) {
  if (component === "runnerCursor" && agent?.thinking_level !== undefined) {
    return "Grok Build does not support a thinking level. Select a variant.";
  }
  if (agent?.harness !== "cursor" && agent?.cursor_variant === undefined) return;
  if (!component) return "SuperPlane could not confirm the configured agent.";
  if (component === "runnerCursor") return;
  if (agent.harness === "cursor") {
    return "Use the configured agent in the YAML or select Grok Build in workspace settings.";
  }
  return "Only Grok Build supports this variant. Remove cursor_variant from the YAML.";
}

function useAutomationSourceEditorAgent({
  organizationId,
  factoryId,
  automationId,
  onboarding,
}: {
  organizationId: string;
  factoryId: string;
  automationId?: string;
  onboarding?: FactoriesFactoryOnboarding;
}) {
  const live = useFactoryCustomAutomation(organizationId, factoryId, automationId);
  const settings = live.data?.settings;
  const membershipWarning = settings?.triggers?.find(
    (trigger) => trigger.startMode === "START_MODE_PR_OPENED",
  )?.orgMembershipWarning;
  const canUseSavedAgent = live.isFetchedAfterMount && !live.isError;
  const { agent, customProvider, ready, blockedProvider } = useCustomAutomationEditorAgent(
    organizationId,
    onboarding,
    automationId,
    canUseSavedAgent ? settings?.agent : undefined,
  );
  return { agent, customProvider, ready, blockedProvider, membershipWarning };
}

function useAutomationHostedModels(
  model: ReturnType<typeof useCustomAutomationSourceDraft>,
  agent: ReturnType<typeof useCustomAutomationEditorAgent>["agent"],
): AutomationHostedModels {
  const { organizationId, factoryId } = useFactoriesLayout();
  const definition = model.definition;
  const isHosted = agent?.component === "runnerSuperPlane";
  const modelSource = isHosted ? "hosted" : agent?.credentialSource === "subscription" ? "subscription" : "byok";
  const { data: hostedModels } = useSelectableLLMModels(organizationId, {
    factoryId,
    sources: [modelSource],
    enabled: !!agent?.component && !model.isYamlOpen,
  });
  const hosted = { models: hostedModels ?? [], savedKey: agent?.model };
  const portableModel = automationModelForYaml(
    definition?.agent?.model,
    agent?.component,
    hosted,
    definition?.agent?.harness,
  );
  useEffect(() => {
    if (
      !agent ||
      model.isYamlOpen ||
      !hostedModels ||
      !definition?.agent?.model ||
      portableModel === definition.agent.model
    )
      return;
    model.editCanvas({ agent: { ...definition.agent, model: portableModel } });
  }, [agent, model, definition, hostedModels, portableModel]);
  return hosted;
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
  if (after.steps !== before.steps && Array.isArray(after.steps)) {
    patch.steps = automationDefinitionSteps(after.steps as PlanningReviewStep[]);
  }
  return { ...patch, ...agentSettingsEdit(before, after, definition, next.components[0]?.component, hosted) };
}

function agentSettingsEdit(
  before: Record<string, unknown>,
  after: Record<string, unknown>,
  definition: AutomationDefinition,
  component: string | undefined,
  hosted?: AutomationHostedModels,
): Partial<Pick<AutomationDefinition, "agent" | "timeout">> {
  const patch: Partial<Pick<AutomationDefinition, "agent" | "timeout">> = {};
  const changes = agentEdits(before, after, component, hosted, definition.agent?.harness);
  if (
    after.executionTimeoutSeconds !== before.executionTimeoutSeconds &&
    typeof after.executionTimeoutSeconds === "number"
  ) {
    const timeout = automationTimeout(after.executionTimeoutSeconds);
    const hasAgentTimeout = definition.agent?.timeout !== undefined;
    if (definition.timeout !== undefined || !hasAgentTimeout) patch.timeout = timeout;
    if (hasAgentTimeout) changes.timeout = timeout;
  }
  if (Object.keys(changes).length) {
    const agent = { ...definition.agent, ...changes };
    patch.agent = Object.values(agent).some((value) => value !== undefined) ? agent : undefined;
  }
  return patch;
}

function agentEdits(
  before: Record<string, unknown>,
  after: Record<string, unknown>,
  component?: string,
  hosted?: AutomationHostedModels,
  harness?: string,
): NonNullable<AutomationDefinition["agent"]> {
  const agent: NonNullable<AutomationDefinition["agent"]> = {};
  if (after.skipSetupCommands !== before.skipSetupCommands) {
    agent.skip_setup_commands = after.skipSetupCommands === true;
  }
  if (after.skipRepositoryCheckout !== before.skipRepositoryCheckout) {
    agent.skip_repository_checkout = after.skipRepositoryCheckout === true;
  }
  if (after.model !== before.model) {
    agent.model = automationModelForYaml(after.model, component, hosted, harness);
  }
  if (after.cursorVariant !== before.cursorVariant) {
    agent.cursor_variant = typeof after.cursorVariant === "string" ? after.cursorVariant : undefined;
  }
  return agent;
}
