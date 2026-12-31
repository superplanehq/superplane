import { useEffect, useRef, useState } from "react";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { FactoryConfigurationReadOnlyTooltip } from "../components/FactoryConfigurationNotice";

import { PRFeedbackSettingsFooter } from "./PRFeedbackSettingsChrome";
import {
  PRFeedbackChecksFields,
  PRFeedbackDiscussionFields,
  PRFeedbackIntegrationsField,
} from "./PRFeedbackSettingsFields";
import type { PlanningReviewAgentSlot } from "./PlanningReviewEditor";
import { PlanningReviewForm } from "./PlanningReviewForm";
import type { PlanningReviewDraft } from "./planningReviewMockup";
import { getApiErrorMessage } from "@/lib/errors";
import { FactoryAutomationSettingsTabs } from "./FactoryAutomationSettingsTabs";
import { FactoryAutomationHistory } from "./FactoryAutomationHistory";
import { useFactoryAutomationNavigation } from "@/hooks/useFactoryAutomationNavigation";
import { PopupHeader, PopupShell } from "./work-order-popup-redesign/popupShared";
import {
  PR_FEEDBACK_SETTINGS_COPY,
  type PRFeedbackDraftSettings,
  type PRFeedbackSettingsTab,
} from "./prFeedbackSettingsModel";
import type { IntakeAutomationGraph } from "./useIntakeAutomationCanvas";

interface PRFeedbackSettingsPopupProps {
  organizationId?: string;
  canEdit?: boolean;
  factoryId?: string;
  githubIntegrationId?: string;
  vcsProvider?: string;
  settings: PRFeedbackDraftSettings;
  automationGraph?: IntakeAutomationGraph;
  automationLoading?: boolean;
  automationError?: boolean;
  onRetryAutomation?: () => void;
  onSave: (next: PRFeedbackDraftSettings) => Promise<void> | void;
  onDelete?: () => Promise<void> | void;
  savePending?: boolean;
  deletePending?: boolean;
  saveError?: string;
  canvasId?: string;
  agent?: PlanningReviewAgentSlot;
  onClose: () => void;
  fixed?: boolean;
  initialTab?: PRFeedbackSettingsTab;
}

export function PRFeedbackSettingsPopup({
  organizationId,
  canEdit = true,
  factoryId,
  githubIntegrationId,
  vcsProvider,
  settings,
  automationGraph,
  automationLoading = false,
  automationError = false,
  onRetryAutomation,
  onSave,
  onDelete: deleteHandler,
  savePending = false,
  deletePending = false,
  saveError,
  canvasId,
  agent,
  onClose,
  fixed = true,
  initialTab = "general",
}: PRFeedbackSettingsPopupProps) {
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  const onDelete = configurationReadOnly || !canEdit ? undefined : deleteHandler;
  const [draft, setDraft] = useState(settings);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [editedAgent, setEditedAgent] = useState<PlanningReviewDraft>();
  const { source } = settings;
  const { agentDraft, canSave } = getSaveEligibility({ agent, editedAgent, canEdit, configurationReadOnly, source });
  const { save, busy, localSaveError } = usePRFeedbackSettingsSave({
    canSave,
    configurationReadOnly,
    settings,
    editedAgent,
    agent,
    onSave,
    savePending,
  });
  const history = useFactoryAutomationNavigation({
    organizationId,
    factoryId,
    graph: automationGraph,
    agent,
    parameter: "prFeedbackSettings",
    initialTab,
    hasAgent: false,
  });
  const { tab, setTab } = history;
  const settingsKey = JSON.stringify(settings);
  const syncedSettingsKey = useRef(settingsKey);
  useEffect(() => {
    if (syncedSettingsKey.current === settingsKey) return;
    syncedSettingsKey.current = settingsKey;
    setDraft(settings);
  }, [settings, settingsKey]);

  function update<K extends keyof PRFeedbackDraftSettings>(key: K, value: PRFeedbackDraftSettings[K]) {
    setDraft((current) => ({ ...current, [key]: value }));
  }

  return (
    <PopupShell testId="pr-feedback-settings" canvas fixed={fixed} onDismiss={onClose}>
      <PopupHeader title={settings.name} onClose={onClose}>
        <FactoryAutomationSettingsTabs
          tab={tab}
          onTabChange={setTab}
          hasAgent={false}
          historyEnabled={history.enabled}
          label={PR_FEEDBACK_SETTINGS_COPY.tabsLabel}
          testId="pr-feedback-settings"
        />
      </PopupHeader>
      {tab === "runs" ? (
        <FactoryAutomationHistory
          organizationId={history.organizationId}
          factoryId={history.factoryId}
          canvasId={canvasId}
          selectedRunId={history.selectedRunId}
          onSelectRun={history.setSelectedRunId}
          loading={automationLoading}
          error={automationError}
          onRetry={onRetryAutomation}
        />
      ) : (
        <PRFeedbackGeneralTab
          organizationId={organizationId}
          githubIntegrationId={githubIntegrationId}
          vcsProvider={vcsProvider}
          draft={draft}
          confirmDelete={confirmDelete}
          agent={agent}
          agentDraft={agentDraft}
          onAgentChange={setEditedAgent}
          saveDisabled={!canSave}
          savePending={busy}
          deletePending={deletePending}
          saveError={localSaveError || saveError}
          onUpdate={(key, value) => update(key, value)}
          onSave={save}
          onDelete={onDelete}
          onConfirmDelete={(next) => setConfirmDelete(next)}
          onClose={onClose}
        />
      )}
      <PRFeedbackHistoryDeleteFooter
        tab={tab}
        draft={draft}
        confirmDelete={confirmDelete}
        deletePending={deletePending}
        saveError={saveError}
        onDelete={onDelete}
        onConfirmDelete={setConfirmDelete}
        onSave={save}
        onClose={onClose}
      />
    </PopupShell>
  );
}

function PRFeedbackHistoryDeleteFooter({
  tab,
  draft,
  confirmDelete,
  deletePending,
  saveError,
  onDelete,
  onConfirmDelete,
  onSave,
  onClose,
}: {
  tab: PRFeedbackSettingsTab;
  draft: PRFeedbackDraftSettings;
  confirmDelete: boolean;
  deletePending?: boolean;
  saveError?: string;
  onDelete?: () => Promise<void> | void;
  onConfirmDelete: (next: boolean) => void;
  onSave: (next: PRFeedbackDraftSettings) => Promise<void> | void;
  onClose: () => void;
}) {
  if (tab !== "runs" || !onDelete) return null;
  return (
    <PRFeedbackSettingsFooter
      draft={draft}
      confirmDelete={confirmDelete}
      deletePending={deletePending}
      saveError={saveError}
      onDelete={onDelete}
      onConfirmDelete={onConfirmDelete}
      onSave={onSave}
      saveDisabled
      historyOnly
      onClose={onClose}
    />
  );
}

function getSaveEligibility({
  agent,
  editedAgent,
  canEdit,
  configurationReadOnly,
  source,
}: {
  agent?: PlanningReviewAgentSlot;
  editedAgent?: PlanningReviewDraft;
  canEdit: boolean;
  configurationReadOnly: boolean;
  source: PRFeedbackDraftSettings["source"];
}) {
  const agentDraft = editedAgent ?? agent?.draft;
  const agentUnavailable = Boolean(agent && (agent.isLoading || !agentDraft?.components.length));
  const canSave = canEdit && (configurationReadOnly ? source === "checks" : !agentUnavailable);
  return { agentDraft, canSave };
}

function usePRFeedbackSettingsSave({
  canSave,
  configurationReadOnly,
  settings,
  editedAgent,
  agent,
  onSave,
  savePending,
}: {
  canSave: boolean;
  configurationReadOnly: boolean;
  settings: PRFeedbackDraftSettings;
  editedAgent?: PlanningReviewDraft;
  agent?: PlanningReviewAgentSlot;
  onSave: PRFeedbackSettingsPopupProps["onSave"];
  savePending: boolean;
}) {
  const [saving, setSaving] = useState(false);
  const [localSaveError, setLocalSaveError] = useState<string>();
  const busy = saving || savePending;

  const save = async (next: PRFeedbackDraftSettings) => {
    if (!canSave || busy) return;
    setSaving(true);
    setLocalSaveError(undefined);
    try {
      if (editedAgent && !configurationReadOnly) {
        if (!agent?.onSave) throw new Error(PR_FEEDBACK_SETTINGS_COPY.saveError);
        await agent.onSave(editedAgent);
      }
      await onSave(configurationReadOnly ? { ...settings, runnerIntegrationIds: next.runnerIntegrationIds } : next);
    } catch (error) {
      setLocalSaveError(getApiErrorMessage(error, PR_FEEDBACK_SETTINGS_COPY.saveError));
      throw error;
    } finally {
      setSaving(false);
    }
  };

  return { save, busy, localSaveError };
}

function PRFeedbackGeneralTab({
  organizationId,
  githubIntegrationId,
  vcsProvider,
  draft,
  confirmDelete,
  agent,
  agentDraft,
  onAgentChange,
  saveDisabled,
  savePending,
  deletePending,
  saveError,
  onUpdate,
  onSave,
  onDelete,
  onConfirmDelete,
  onClose,
}: {
  organizationId?: string;
  githubIntegrationId?: string;
  vcsProvider?: string;
  draft: PRFeedbackDraftSettings;
  confirmDelete: boolean;
  agent?: PlanningReviewAgentSlot;
  agentDraft?: PlanningReviewDraft;
  onAgentChange: (next: PlanningReviewDraft) => void;
  saveDisabled: boolean;
  savePending?: boolean;
  deletePending?: boolean;
  saveError?: string;
  onUpdate: <K extends keyof PRFeedbackDraftSettings>(key: K, value: PRFeedbackDraftSettings[K]) => void;
  onSave: (next: PRFeedbackDraftSettings) => Promise<void> | void;
  onDelete?: () => Promise<void> | void;
  onConfirmDelete: (next: boolean) => void;
  onClose: () => void;
}) {
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  const checks = draft.source === "checks";

  return (
    <>
      <FactoryConfigurationReadOnlyTooltip>
        <div inert={savePending || undefined} className="min-h-0 flex-1 overflow-y-auto px-6 py-6">
          <div className="mx-auto flex w-full max-w-xl flex-col gap-6">
            <fieldset disabled={saveDisabled} className="flex min-w-0 flex-col gap-6 border-0 p-0">
              {agent?.isLoading ? (
                <p role="status" className="text-sm text-muted-foreground">
                  Loading model settings...
                </p>
              ) : agentDraft?.components.length ? (
                <PlanningReviewForm
                  draft={agentDraft}
                  onChange={onAgentChange}
                  organizationId={agent?.organizationId}
                  factoryId={agent?.factoryId}
                  appearance="fields"
                  view="pr-feedback"
                  showResources={false}
                  showConcurrency={false}
                  disabled={savePending || saveDisabled}
                />
              ) : agent ? (
                <p role="alert" className="text-sm text-destructive">
                  Could not load model settings.
                </p>
              ) : null}
              <fieldset disabled={configurationReadOnly} className="flex min-w-0 flex-col gap-6 border-0 p-0">
                {checks ? (
                  <PRFeedbackChecksFields
                    organizationId={organizationId}
                    githubIntegrationId={githubIntegrationId}
                    draft={draft}
                    onUpdate={onUpdate}
                  />
                ) : (
                  <PRFeedbackDiscussionFields
                    organizationId={organizationId}
                    githubIntegrationId={githubIntegrationId}
                    vcsProvider={vcsProvider}
                    draft={draft}
                    onUpdate={onUpdate}
                  />
                )}
              </fieldset>
            </fieldset>
            {checks ? (
              <fieldset disabled={saveDisabled} className="border-0 p-0">
                <PRFeedbackIntegrationsField
                  organizationId={organizationId}
                  value={draft.runnerIntegrationIds}
                  onChange={(value) => onUpdate("runnerIntegrationIds", value)}
                />
              </fieldset>
            ) : null}
          </div>
        </div>
      </FactoryConfigurationReadOnlyTooltip>
      <PRFeedbackSettingsFooter
        draft={draft}
        confirmDelete={confirmDelete}
        savePending={savePending}
        saveDisabled={saveDisabled}
        deletePending={deletePending}
        saveError={saveError}
        onSave={onSave}
        onDelete={onDelete}
        onConfirmDelete={onConfirmDelete}
        onClose={onClose}
      />
    </>
  );
}
