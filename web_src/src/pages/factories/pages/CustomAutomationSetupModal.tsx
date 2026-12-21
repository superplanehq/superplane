import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { History, Settings } from "lucide-react";
import { useState, type ReactNode } from "react";
import {
  AutomationSourceError,
  useCustomAutomationSource,
  useDeleteCustomAutomationSource,
  useSaveCustomAutomationSource,
} from "@/hooks/useCustomAutomationSource";
import { useDeleteFactoryAutomation } from "@/hooks/useFactoryData";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { useProtectCustomAutomationDraft } from "@/hooks/useProtectCustomAutomationDraft";
import { getApiErrorMessage } from "@/lib/errors";
import { showErrorToast, showSuccessToast } from "@/lib/toast";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/ui/alertDialog";

import { useFactoriesLayout } from "../layout/factoriesLayoutContext";
import type { CustomAutomationColumn } from "../lib/customAutomation";
import { automationDefinitionYaml, newAutomationDefinition } from "../lib/customAutomationDefinition";
import { FactoryAutomationRunHistory } from "./automationRunHistory/FactoryAutomationRunHistory";
import { CustomAutomationSetupForm } from "./CustomAutomationSetupForm";
import { CustomAutomationSourceEditor } from "./CustomAutomationSourceEditor";
import { useCustomAutomationSourceDraft } from "@/hooks/useCustomAutomationSourceDraft";
import { useAutomationRunNavigation } from "./useAutomationRunNavigation";
import { useCustomAutomationSetupPage } from "./useCustomAutomationSetupPage";
import { factoryColumnAutomationViewPath } from "../lib/factoryPagePaths";
import { FactoryConfigurationNotice } from "../components/FactoryConfigurationNotice";

type CustomAutomationSetupModalProps = {
  automationId?: string;
  columnKey?: CustomAutomationColumn;
  yamlEnabled?: boolean;
  onClose: () => void;
};

export function CustomAutomationSetupModal(props: CustomAutomationSetupModalProps) {
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  if (configurationReadOnly && !props.automationId) {
    return (
      <Dialog open onOpenChange={(open) => !open && props.onClose()}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Create automation</DialogTitle>
          </DialogHeader>
          <FactoryConfigurationNotice />
        </DialogContent>
      </Dialog>
    );
  }
  const key = props.automationId ?? "new";
  return props.yamlEnabled ? (
    <AutomationSourceModal key={key} {...props} />
  ) : (
    <LegacyAutomationModal key={key} {...props} />
  );
}

function LegacyAutomationModal({
  automationId,
  columnKey,
  onClose,
  expectedLiveVersionId,
}: CustomAutomationSetupModalProps & { expectedLiveVersionId?: string }) {
  const { organizationId, factoryId, routeSegment, factory } = useFactoriesLayout();
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  const model = useCustomAutomationSetupPage({
    organizationId,
    factoryId,
    factoryKey: routeSegment,
    factory: factory ?? undefined,
    automationId,
    expectedLiveVersionId,
    columnKey,
  });
  const deleteAutomation = useDeleteFactoryAutomation(organizationId, factoryId);
  const deleting = deleteAutomation.isPending;
  const handleDelete = async () => {
    if (!automationId || configurationReadOnly) {
      return;
    }
    try {
      await deleteAutomation.mutateAsync(automationId);
      showSuccessToast("Automation deleted.");
      onClose();
    } catch (error) {
      showErrorToast(getApiErrorMessage(error, "SuperPlane could not delete the automation."));
    }
  };

  const loading = Boolean(
    automationId &&
      (model.described.isPending ||
        (expectedLiveVersionId && !model.described.isFetchedAfterMount && !model.described.isError)),
  );
  const failure = automationId && model.described.isError ? model.described.error : null;
  return (
    <AutomationDialog automationId={automationId} busy={model.saving || deleting} onClose={onClose}>
      {loading || failure || model.accessMessage ? (
        <AutomationLoadState
          loading={loading}
          error={failure}
          accessMessage={model.accessMessage}
          onClose={onClose}
          onRetry={() => void model.described.refetch()}
          canvasHref={
            automationId ? factoryColumnAutomationViewPath(organizationId, routeSegment, automationId) : undefined
          }
        />
      ) : (
        <CustomAutomationSetupForm
          name={model.name}
          icon={model.icon}
          triggers={model.triggers}
          columnKey={model.columnKey}
          draft={model.draft}
          showModel={model.showModel}
          organizationId={organizationId}
          factoryId={factoryId}
          factoryKey={routeSegment}
          saving={model.saving}
          deleting={deleting}
          error={model.saveError}
          onNameChange={model.setName}
          onIconChange={model.setIcon}
          onTriggersChange={model.setTriggers}
          onDraftChange={model.setDraft}
          onSave={() => {
            if (configurationReadOnly) return;
            void model.save().then((saved) => saved && onClose());
          }}
          onDelete={automationId ? () => void handleDelete() : undefined}
          onClose={onClose}
        />
      )}
    </AutomationDialog>
  );
}

function AutomationSourceModal(props: CustomAutomationSetupModalProps) {
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  const { automationId, columnKey = "verify", onClose } = props;
  const [formVersion, setFormVersion] = useState<string>();
  const { organizationId, factoryId, routeSegment } = useFactoriesLayout();
  const source = useCustomAutomationSource(organizationId, factoryId, automationId);
  const safeFormVersion = source.error instanceof AutomationSourceError ? source.error.formVersion : undefined;
  const awaitingSource = Boolean(automationId && (!source.data || !source.isFetchedAfterMount));
  const draft = useCustomAutomationSourceDraft(
    source.data?.yaml ?? automationDefinitionYaml(newAutomationDefinition(columnKey)),
    source.data?.stage ?? columnKey,
    source.data?.revision,
  );
  const save = useSaveCustomAutomationSource(organizationId, factoryId, automationId);
  const remove = useDeleteCustomAutomationSource(organizationId, factoryId, automationId);
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  const busy = save.isPending || remove.isPending;
  const requestClose = () => {
    if (busy) return;
    if (draft.dirty) {
      setConfirmDiscard(true);
      return;
    }
    onClose();
  };

  useProtectCustomAutomationDraft(draft.dirty);

  if (formVersion) return <LegacyAutomationModal {...props} expectedLiveVersionId={formVersion} />;

  const handleSave = () => {
    if (busy || configurationReadOnly) return;
    save.mutate({ stage: draft.stage, yaml: draft.source, expectedRevision: draft.revision }, { onSuccess: onClose });
  };
  const handleDelete = () => {
    if (busy || configurationReadOnly) return;
    remove.mutate(undefined, {
      onSuccess: () => {
        showSuccessToast("Automation deleted.");
        onClose();
      },
      onError: (error) => showErrorToast(getApiErrorMessage(error, "SuperPlane could not delete the automation.")),
    });
  };

  return (
    <>
      <AutomationDialog
        automationId={automationId}
        busy={busy}
        onClose={requestClose}
        editorAction={
          !awaitingSource && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={busy}
              onClick={draft.isYamlOpen ? draft.openVisualEditor : draft.openYaml}
            >
              {draft.isYamlOpen ? "Open visual editor" : configurationReadOnly ? "View YAML" : "Edit YAML"}
            </Button>
          )
        }
      >
        {awaitingSource ? (
          <AutomationLoadState
            loading={!source.isError || source.isFetching}
            error={source.error}
            onClose={onClose}
            onRetry={() => void source.refetch()}
            onEditInForm={safeFormVersion ? () => setFormVersion(safeFormVersion) : undefined}
            canvasHref={
              automationId ? factoryColumnAutomationViewPath(organizationId, routeSegment, automationId) : undefined
            }
          />
        ) : (
          <CustomAutomationSourceEditor
            key={`${draft.stage}:${draft.revision ?? "new"}`}
            automationId={automationId}
            model={draft}
            stage={draft.stage}
            saving={save.isPending}
            deleting={remove.isPending}
            error={
              save.error && save.variables?.yaml === draft.source
                ? save.error.message
                : draft.hasNewerRevision
                  ? "This automation changed. Your draft is kept. Copy your changes, then reopen the automation to use the current revision."
                  : ""
            }
            onSave={handleSave}
            onDelete={automationId ? handleDelete : undefined}
            onClose={requestClose}
          />
        )}
      </AutomationDialog>
      <AlertDialog open={confirmDiscard} onOpenChange={setConfirmDiscard}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Discard unsaved changes?</AlertDialogTitle>
            <AlertDialogDescription>Your changes to this automation will be lost.</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Keep editing</AlertDialogCancel>
            <AlertDialogAction onClick={onClose}>Discard changes</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}

function AutomationDialog({
  automationId,
  busy = false,
  onClose,
  editorAction,
  children,
}: {
  automationId?: string;
  busy?: boolean;
  onClose: () => void;
  editorAction?: ReactNode;
  children: ReactNode;
}) {
  const { organizationId, factoryId } = useFactoriesLayout();
  const editing = Boolean(automationId);
  const { tab, setTab, selectedRunId, setSelectedRunId } = useAutomationRunNavigation(editing);
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) onClose();
      }}
    >
      <DialogContent
        size="large"
        className="flex h-[min(52rem,calc(100vh-5rem))] w-[min(84rem,calc(100vw-5rem))] !max-w-none flex-col gap-0 overflow-hidden p-0"
        showCloseButton={!busy}
        data-testid="custom-automation-setup-modal"
        onEscapeKeyDown={(event) => {
          const editor = event.target instanceof HTMLElement ? event.target.closest(".monaco-editor") : null;
          // Radix handles Escape before Monaco can dismiss its authoring widgets.
          const widgets = editor?.querySelectorAll(".suggest-widget, .parameter-hints-widget") ?? [];
          if (Array.from(widgets).some((widget) => widget.getClientRects().length > 0)) {
            event.preventDefault();
          }
        }}
      >
        <Tabs
          value={tab}
          onValueChange={(value) => setTab(value === "runs" ? "runs" : "automation")}
          className="min-h-0 flex-1"
        >
          <DialogHeader className="shrink-0 border-b border-border px-5 py-4 pr-12">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <DialogTitle>{editing ? "Edit automation" : "Create automation"}</DialogTitle>
              {tab === "automation" ? editorAction : null}
            </div>
            {editing ? (
              <TabsList aria-label="Automation sections" className="mt-3">
                <TabsTrigger value="automation">
                  <Settings aria-hidden />
                  Configuration
                </TabsTrigger>
                <TabsTrigger value="runs">
                  <History aria-hidden />
                  Runs
                </TabsTrigger>
              </TabsList>
            ) : null}
          </DialogHeader>
          <TabsContent
            value="automation"
            forceMount
            hidden={tab !== "automation"}
            className="min-h-0 flex flex-col data-[state=inactive]:hidden"
          >
            {children}
          </TabsContent>
          {automationId ? (
            <TabsContent value="runs" className="min-h-0 flex flex-col data-[state=inactive]:hidden">
              <FactoryAutomationRunHistory
                canvasId={automationId}
                organizationId={organizationId}
                factoryId={factoryId}
                selectedRunId={selectedRunId}
                onSelectRun={setSelectedRunId}
              />
            </TabsContent>
          ) : null}
        </Tabs>
      </DialogContent>
    </Dialog>
  );
}

function AutomationLoadState({
  loading,
  error,
  accessMessage,
  onClose,
  onRetry,
  onEditInForm,
  canvasHref,
}: {
  loading: boolean;
  error: unknown;
  accessMessage?: string;
  onClose: () => void;
  onRetry: () => void;
  onEditInForm?: () => void;
  canvasHref?: string;
}) {
  if (loading) {
    return (
      <div className="flex min-h-0 flex-1 items-center justify-center text-sm text-muted-foreground" role="status">
        Loading automation…
      </div>
    );
  }

  if (accessMessage && !error) return <p role="status">{accessMessage}</p>;

  return (
    <div className="flex min-h-0 flex-1 items-center justify-center px-6">
      <div className="flex max-w-md flex-col items-center gap-3 text-center">
        <p className="whitespace-pre-line text-sm text-destructive" role="alert">
          {getApiErrorMessage(error, "SuperPlane could not load the automation.")}
        </p>
        <div className="flex gap-2">
          <Button type="button" variant="outline" onClick={onClose}>
            Close
          </Button>
          {onEditInForm ? (
            <Button type="button" variant="outline" onClick={onEditInForm}>
              Edit in form
            </Button>
          ) : null}
          {canvasHref ? (
            <Button type="button" variant="outline" asChild>
              <a href={canvasHref}>Open full canvas</a>
            </Button>
          ) : null}
          <Button type="button" onClick={onRetry}>
            Try again
          </Button>
        </div>
      </div>
    </div>
  );
}
