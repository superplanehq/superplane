import { useFactoryConfigurationPolicy } from "@/hooks/useFactoryConfigurationPolicy";
import { Button } from "@/components/ui/button";
import {
  useFactory,
  useFactoryAutomations,
  useUpdateFactory,
  useDeleteFactoryAutomation,
} from "@/hooks/useFactoryData";
import { usePermissions } from "@/contexts/usePermissions";
import { getApiErrorMessage } from "@/lib/errors";
import { useState } from "react";

import { findBacklogAutomationApp } from "../lib/linePhaseRuns";
import { PlanningSettingsPopup } from "./PlanningSettingsPopup";
import { PopupHeader, PopupShell } from "./work-order-popup-redesign/popupShared";
import {
  PLANNING_SETTINGS_COPY,
  planningAutoStartLines,
  planningSettingsFromFactory,
  planningSettingsToApi,
  type PlanningSettingsTab,
} from "./planningSettingsModel";
import { useColumnCanvasAgentEditor } from "./useColumnCanvasAgentEditor";
import { useIntakeAutomationCanvas } from "./useIntakeAutomationCanvas";

const REFINE_TASK_NODE_ID = "refine-task";

interface PlanningSettingsHostProps {
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  lineId?: string;
  initialTab?: PlanningSettingsTab;
  onClose: () => void;
}

export function PlanningSettingsHost({
  organizationId,
  factoryId,
  factoryKey,
  initialTab = "general",
  onClose,
}: PlanningSettingsHostProps) {
  const factoryQuery = useFactory(organizationId, factoryId);
  const appsQuery = useFactoryAutomations(organizationId, factoryId);
  const canvasId = findBacklogAutomationApp(appsQuery.data ?? [])?.id;

  if (factoryQuery.isPending) {
    return (
      <PopupShell testId="planning-settings" canvas fixed onDismiss={onClose}>
        <PopupHeader title={PLANNING_SETTINGS_COPY.title} onClose={onClose} />
        <p className="workspace-body-text px-6 py-6 text-muted-foreground">{PLANNING_SETTINGS_COPY.loading}</p>
      </PopupShell>
    );
  }

  if (factoryQuery.isError || !factoryQuery.data) {
    return (
      <PopupShell testId="planning-settings" canvas fixed onDismiss={onClose}>
        <PopupHeader title={PLANNING_SETTINGS_COPY.title} onClose={onClose} />
        <div className="flex items-center gap-3 px-6 py-6">
          <p className="workspace-body-text text-destructive">{PLANNING_SETTINGS_COPY.loadError}</p>
          <Button type="button" variant="outline" size="sm" onClick={() => void factoryQuery.refetch()}>
            {PLANNING_SETTINGS_COPY.retry}
          </Button>
        </div>
      </PopupShell>
    );
  }

  return (
    <PlanningSettingsLoaded
      organizationId={organizationId}
      factoryId={factoryId}
      factoryKey={factoryKey}
      canvasId={canvasId}
      canvasLoading={appsQuery.isPending}
      canvasError={appsQuery.isError}
      onRetryCanvas={() => void appsQuery.refetch()}
      lines={planningAutoStartLines(factoryQuery.data)}
      settings={planningSettingsFromFactory(factoryQuery.data)}
      title={findBacklogAutomationApp(appsQuery.data ?? [])?.name?.trim() || PLANNING_SETTINGS_COPY.title}
      initialTab={initialTab}
      onClose={onClose}
    />
  );
}

function PlanningSettingsLoaded({
  organizationId,
  factoryId,
  factoryKey,
  canvasId,
  canvasLoading,
  canvasError,
  onRetryCanvas,
  lines,
  settings,
  title,
  initialTab,
  onClose,
}: {
  organizationId: string;
  factoryId: string;
  factoryKey: string;
  lineId?: string;
  canvasId?: string;
  canvasLoading: boolean;
  canvasError: boolean;
  onRetryCanvas: () => void;
  lines: ReturnType<typeof planningAutoStartLines>;
  settings: ReturnType<typeof planningSettingsFromFactory>;
  title: string;
  initialTab?: PlanningSettingsTab;
  onClose: () => void;
}) {
  const [saveError, setSaveError] = useState<string | undefined>();
  const automation = useIntakeAutomationCanvas(organizationId, canvasId);
  const agent = useColumnCanvasAgentEditor(organizationId, canvasId, {
    preferredAgentNodeId: REFINE_TASK_NODE_ID,
  });
  const updateFactory = useUpdateFactory(organizationId, factoryId);
  const deleteAutomation = useDeleteFactoryAutomation(organizationId, factoryId);
  const { canAct } = usePermissions();
  const { isManaged } = useFactoryConfigurationPolicy();

  return (
    <PlanningSettingsPopup
      key={canvasId ?? factoryId}
      organizationId={organizationId}
      factoryId={factoryId}
      title={title}
      lines={lines}
      settings={settings}
      automationGraph={automation.graph}
      automationLoading={canvasLoading || automation.isLoading}
      automationError={canvasError || automation.isError}
      onRetryAutomation={() => {
        onRetryCanvas();
        void automation.refetch();
      }}
      savePending={updateFactory.isPending}
      saveError={saveError}
      deletePending={deleteAutomation.isPending}
      onDelete={
        canvasId && canAct("factories", "update") && !isManaged
          ? async () => {
              await deleteAutomation.mutateAsync(canvasId);
              onClose();
            }
          : undefined
      }
      onSave={async (next) => {
        if (isManaged) return;
        setSaveError(undefined);
        try {
          await updateFactory.mutateAsync({ planning: planningSettingsToApi(next) });
        } catch (error) {
          const message = getApiErrorMessage(error, PLANNING_SETTINGS_COPY.saveError);
          setSaveError(message);
          throw error;
        }
      }}
      canvasId={canvasId}
      agent={{
        draft: agent.draft ?? undefined,
        isLoading: canvasLoading || agent.isLoading,
        organizationId,
        factoryId,
        factoryKey,
        automationId: canvasId,
        onSave: agent.save,
      }}
      onClose={onClose}
      initialTab={initialTab}
    />
  );
}
