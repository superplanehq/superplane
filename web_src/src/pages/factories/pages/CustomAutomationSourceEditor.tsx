import {
  ClaudeSubscriptionAccessContext,
  CursorSubscriptionAccessContext,
} from "../subscriptions/subscriptionActionContext";
import { MODEL_SOURCE_UNAVAILABLE } from "@/lib/subscriptionAssignment";
import { AutomationIntegrationSettings } from "./AutomationIntegrationSettings";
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
  const live = useFactoryCustomAutomation(organizationId, factoryId, automationId);
  const membershipWarning = live.data?.settings?.triggers?.find(
    (trigger) => trigger.startMode === "START_MODE_PR_OPENED",
  )?.orgMembershipWarning;
  const claude = useContext(ClaudeSubscriptionAccessContext);
  const cursor = useContext(CursorSubscriptionAccessContext);
  const { agent, customProvider, ready, blockedProvider } = useCustomAutomationEditorAgent(
    organizationId,
    factory?.onboarding,
    automationId,
    live.isFetchedAfterMount && !live.isError ? live.data?.settings?.agent : undefined,
  );
  const [formTriggers, setFormTriggers] = useState<CustomAutomationTrigger[]>();
  const [saveError, setSaveError] = useState("");
  const hosted = useAutomationHostedModels(model, agent);

  const needsCursor =
    definition?.agent?.harness === "cursor" || (!definition?.agent?.credentials && blockedProvider === "cursor");
  const needsClaude = usesClaudeCredentials(definition?.agent, blockedProvider === "claude");
  const access = needsCursor ? cursor : needsClaude ? claude : undefined;
  if (access?.message) return <p role="status">{access.message}</p>;
  const mismatchedCursor = ready && definition?.agent?.harness === "cursor" && agent?.component !== "runnerCursor";
  const unavailableSource = automationSourceProblem(access?.enabled, mismatchedCursor);

  const save = () => {
    if (unavailableSource) return;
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
      showModel={ready && !mismatchedCursor}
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

function automationSourceProblem(enabled: boolean | undefined, mismatchedCursor: boolean) {
  if (enabled === false) return MODEL_SOURCE_UNAVAILABLE;
  if (mismatchedCursor) return "Use the configured agent in the YAML or select Grok Build in workspace settings.";
}

function usesClaudeCredentials(agent: AutomationDefinition["agent"], inherited: boolean) {
  if (!agent?.credentials) return inherited;
  return agent.harness === "claude-code" && agent.credentials.source === "subscription";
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
    if (model.isYamlOpen || !hostedModels || !definition?.agent?.model || portableModel === definition.agent.model)
      return;
    model.editCanvas({ agent: { ...definition.agent, model: portableModel } });
  }, [model, definition, hostedModels, portableModel]);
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
  const changes = agentEdits(before, after, next.components[0]?.component, hosted, definition.agent?.harness);
  if (
    after.executionTimeoutSeconds !== before.executionTimeoutSeconds &&
    typeof after.executionTimeoutSeconds === "number"
  ) {
    const timeout = automationTimeout(after.executionTimeoutSeconds);
    if (definition.timeout !== undefined || definition.agent?.timeout === undefined) patch.timeout = timeout;
    if (definition.agent?.timeout !== undefined) changes.timeout = timeout;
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
