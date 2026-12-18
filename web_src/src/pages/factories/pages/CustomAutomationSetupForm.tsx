import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { CircleAlert } from "lucide-react";
import { useRef, useState, type ReactNode } from "react";
import { reorderListItems } from "@/lib/reorderListItems";
import { useListFieldDragReorder } from "@/ui/configurationFieldRenderer/useListFieldDragReorder";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { useFactoryAgentResources } from "@/hooks/useFactoryAgentResources";
import { FactoryConfigurationReadOnlyFields } from "../components/FactoryConfigurationNotice";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import { prOpenedRepositoryError, prOpenedRepositoryChoices } from "../lib/prOpenedRepositories";

import { type CustomAutomationColumn, type CustomAutomationTrigger } from "../lib/customAutomation";
import { AutomationFlow } from "./customAutomationSetupFlow";
import { StepEditor } from "./customAutomationStepEditor";
import { TriggerEditor } from "./CustomAutomationTriggerEditor";
import type { PlanningReviewDraft, PlanningReviewStep } from "./planningReviewMockup";

type CustomAutomationSetupFormProps = {
  name: string;
  icon: string;
  triggers: CustomAutomationTrigger[];
  columnKey?: CustomAutomationColumn;
  draft: PlanningReviewDraft;
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  saving: boolean;
  deleting: boolean;
  error: string;
  asCode?: boolean;
  integrationSettings?: ReactNode;
  showModel?: boolean;
  onNameChange: (name: string) => void;
  onIconChange: (icon: string) => void;
  onTriggersChange: (triggers: CustomAutomationTrigger[]) => void;
  onDraftChange: (draft: PlanningReviewDraft) => void;
  onSave: () => void;
  onDelete?: () => void;
  onClose: () => void;
};

export function CustomAutomationSetupForm(props: CustomAutomationSetupFormProps) {
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  const {
    name,
    icon,
    triggers,
    columnKey = "verify",
    draft,
    organizationId,
    factoryId,
    factoryKey,
    saving,
    deleting,
    error,
    asCode,
    showModel,
    onNameChange,
    onIconChange,
    onTriggersChange,
    onDraftChange,
    onSave,
    onDelete,
    onClose,
  } = props;
  const { repositories, repositoryError, lookupFailed, retryAction } = usePROpenedRepositoryLookup(props);
  const [selectedStep, setSelectedStep] = useState<number | null>(null);
  const component = draft.components[0];
  const steps = (component?.configuration.steps as PlanningReviewStep[] | undefined) ?? [];
  const activeStep = selectedStep === null ? undefined : steps[selectedStep];
  const { updateStep, addStep, removeStepAt, moveStepAt, reorderSteps } = useStepList(
    draft,
    component,
    selectedStep,
    setSelectedStep,
    onDraftChange,
  );
  const rowRefs = useRef<Array<HTMLDivElement | null>>([]);
  const [, setOpenItem] = useState("");
  const { renderedItems, startDrag } = useListFieldDragReorder({
    items: steps,
    allowReorder: !configurationReadOnly,
    useAccordion: false,
    onChange: (next) => reorderSteps(next as PlanningReviewStep[]),
    setOpenItem,
    rowRefs,
  });
  const renderedSteps = renderedItems as PlanningReviewStep[];
  // Preview positions change, but the editor continues to use the selected draft object.
  const previewSelection = activeStep ? renderedSteps.indexOf(activeStep) : null;

  return (
    <div className="flex min-h-0 flex-1 flex-col" data-testid="custom-automation-setup">
      <div className="flex min-h-0 flex-1" inert={saving || deleting}>
        <AutomationFlow
          columnKey={columnKey}
          asCode={asCode}
          triggers={triggers}
          steps={renderedSteps}
          selectedStep={previewSelection}
          rowRefs={rowRefs}
          onSelectTrigger={() => setSelectedStep(null)}
          onSelectStep={(index) => setSelectedStep(steps.indexOf(renderedSteps[index]))}
          onStartDrag={(event, index) => startDrag(event, index, "")}
          onRemoveStep={(index) => removeStepAt(steps.indexOf(renderedSteps[index]))}
          onAddStep={addStep}
        />
        <div className="min-h-0 flex-1 overflow-y-auto bg-background">
          {activeStep ? (
            <FactoryConfigurationReadOnlyFields>
              <StepEditor
                step={activeStep}
                position={selectedStep ?? 0}
                stepCount={steps.length}
                onChange={updateStep}
                onMove={(offset) => selectedStep !== null && moveStepAt(selectedStep, offset)}
                onRemove={() => selectedStep !== null && removeStepAt(selectedStep)}
                organizationId={organizationId}
                asCode={asCode}
              />
            </FactoryConfigurationReadOnlyFields>
          ) : (
            <>
              <TriggerEditor
                columnKey={columnKey}
                showModel={showModel}
                name={name}
                icon={icon}
                triggers={triggers}
                repositories={repositories}
                repositoryMessage={lookupFailed ? "" : repositoryError}
                onTriggersChange={onTriggersChange}
                draft={draft}
                organizationId={organizationId}
                factoryId={factoryId}
                factoryKey={factoryKey}
                onNameChange={onNameChange}
                onIconChange={onIconChange}
                onDraftChange={onDraftChange}
              />
              {props.integrationSettings}
            </>
          )}
        </div>
      </div>
      <CustomAutomationSetupFooter
        saving={saving}
        deleting={deleting}
        saveDisabled={Boolean(repositoryError)}
        error={lookupFailed ? repositoryError : error || (activeStep ? repositoryError : "")}
        errorAction={retryAction}
        onSave={onSave}
        onDelete={onDelete}
        onClose={onClose}
      />
    </div>
  );
}

function usePROpenedRepositoryLookup({
  triggers,
  organizationId,
  factoryId,
}: Pick<CustomAutomationSetupFormProps, "triggers" | "organizationId" | "factoryId">) {
  const onboarding = useOptionalFactoriesLayout()?.factory?.onboarding;
  const selected = triggers.find((trigger) => trigger.mode === "pr_opened")?.repositories;
  const contextRepos = useFactoryAgentResources(organizationId, factoryId, "KIND_CONTEXT_REPO", selected !== undefined);
  const repositories = contextRepos.isSuccess ? prOpenedRepositoryChoices(onboarding, contextRepos.data) : undefined;
  const lookupFailed = selected !== undefined && contextRepos.isError;
  return {
    repositories,
    lookupFailed,
    repositoryError: lookupFailed
      ? "SuperPlane could not load the workspace repositories."
      : prOpenedRepositoryError(selected, repositories),
    retryAction: lookupFailed ? (
      <LoadingButton
        type="button"
        variant="outline"
        size="sm"
        loading={contextRepos.isFetching}
        loadingText="Retrying…"
        onClick={() => void contextRepos.refetch()}
      >
        Retry repository lookup
      </LoadingButton>
    ) : undefined,
  };
}

function useStepList(
  draft: PlanningReviewDraft,
  component: PlanningReviewDraft["components"][number] | undefined,
  selectedStep: number | null,
  setSelectedStep: (value: number | null) => void,
  onDraftChange: (draft: PlanningReviewDraft) => void,
) {
  const steps = (component?.configuration.steps as PlanningReviewStep[] | undefined) ?? [];
  const updateSteps = (nextSteps: PlanningReviewStep[]) => {
    if (!component) return;
    onDraftChange({
      ...draft,
      components: draft.components.map((entry) =>
        entry.id === component.id ? { ...entry, configuration: { ...entry.configuration, steps: nextSteps } } : entry,
      ),
    });
  };
  const reorderSteps = (nextSteps: PlanningReviewStep[]) => {
    if (nextSteps.every((step, index) => step === steps[index])) return;
    updateSteps(nextSteps);
    if (selectedStep !== null) {
      setSelectedStep(nextSteps.indexOf(steps[selectedStep]));
    }
  };
  return {
    reorderSteps,
    updateStep: (nextStep: PlanningReviewStep) => {
      if (selectedStep === null) return;
      updateSteps(steps.map((step, index) => (index === selectedStep ? nextStep : step)));
    },
    addStep: () => {
      updateSteps([...steps, { name: "New step", type: "bash", command: "" }]);
      setSelectedStep(steps.length);
    },
    removeStepAt: (position: number) => {
      updateSteps(steps.filter((_, index) => index !== position));
      if (selectedStep === position) {
        setSelectedStep(null);
      } else if (selectedStep !== null && selectedStep > position) {
        setSelectedStep(selectedStep - 1);
      }
    },
    moveStepAt: (position: number, offset: -1 | 1) => {
      reorderSteps(reorderListItems(steps, position, position + offset));
    },
  };
}

export function CustomAutomationSetupFooter({
  error,
  errorAction,
  saving,
  deleting,
  saveDisabled,
  onSave,
  onDelete,
  onClose,
}: {
  error: string;
  errorAction?: ReactNode;
  saving: boolean;
  deleting: boolean;
  saveDisabled?: boolean;
  onSave: () => void;
  onDelete?: () => void;
  onClose: () => void;
}) {
  const [confirmDelete, setConfirmDelete] = useState(false);
  return (
    <footer className="flex shrink-0 flex-col gap-3 border-t border-border bg-popover px-6 py-4">
      {error ? (
        <div
          className="flex w-full items-center gap-2 rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2.5 text-sm font-medium text-destructive"
          role="alert"
        >
          <CircleAlert className="size-4 shrink-0" aria-hidden />
          <p className="flex-1 whitespace-pre-line">{error}</p>
          {errorAction}
        </div>
      ) : null}
      <div className="flex w-full items-center justify-between gap-3">
        <FactoryConfigurationReadOnlyFields className="flex">
          {onDelete ? (
            confirmDelete ? (
              <div className="flex items-center gap-2">
                <span className="text-sm text-destructive">Delete this automation?</span>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={deleting}
                  onClick={() => setConfirmDelete(false)}
                >
                  Keep
                </Button>
                <LoadingButton
                  type="button"
                  variant="destructive"
                  size="sm"
                  loading={deleting}
                  loadingText="Deleting…"
                  onClick={onDelete}
                >
                  Delete
                </LoadingButton>
              </div>
            ) : (
              <Button type="button" variant="ghost" size="sm" disabled={saving} onClick={() => setConfirmDelete(true)}>
                Delete
              </Button>
            )
          ) : null}
        </FactoryConfigurationReadOnlyFields>
        <div className="flex gap-3">
          <Button type="button" variant="outline" onClick={onClose} disabled={saving || deleting}>
            Cancel
          </Button>
          <FactoryConfigurationReadOnlyFields className="flex">
            <LoadingButton
              type="button"
              loading={saving}
              loadingText="Saving…"
              disabled={deleting || saveDisabled}
              onClick={onSave}
              data-testid="custom-automation-save"
            >
              Save
            </LoadingButton>
          </FactoryConfigurationReadOnlyFields>
        </div>
      </div>
    </footer>
  );
}
