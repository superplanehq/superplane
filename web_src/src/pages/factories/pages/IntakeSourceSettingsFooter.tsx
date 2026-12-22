import { usesSubscriptionRoundRobin } from "@/lib/subscriptionAssignment";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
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
import { useState } from "react";

import {
  INTAKE_SETTINGS_COPY,
  intakeSourceSupportsDefaultOwner,
  linearIntakeScopeMissing,
  normalizeIntakeSourceSettings,
  type IntakeSourceSettings,
} from "./intakeSourceSettingsModel";
import { LINEAR_INTAKE_SETUP_COPY } from "./linearIntakeSetupCopy";
import { SENTRY_INTAKE_SETUP_COPY } from "./sentryIntakeSetupCopy";
import type { LineIntakeSourceId } from "./lineIntakeModel";
import { slackBindingMissing } from "./slackIntakeScope";

type IntakeSourceSettingsFooterProps = {
  sourceId: LineIntakeSourceId;
  draft: IntakeSourceSettings;
  linearLabelsRequired?: boolean;
  linearProjectsRequired?: boolean;
  canEdit?: boolean;
  getDraft: () => IntakeSourceSettings;
  savePending?: boolean;
  saveError?: string;
  deletePending: boolean;
  deleteError?: string;
  onDelete?: () => Promise<void> | void;
  onSave: (next: IntakeSourceSettings) => Promise<void> | void;
  onClose: () => void;
  historyOnly?: boolean;
};

export function IntakeSourceSettingsFooter({
  sourceId,
  draft,
  linearLabelsRequired = false,
  linearProjectsRequired = false,
  canEdit = true,
  savePending,
  saveError,
  deletePending,
  deleteError,
  onDelete,
  getDraft,
  onSave,
  onClose,
  historyOnly = false,
}: IntakeSourceSettingsFooterProps) {
  const [deleteOpen, setDeleteOpen] = useState(false);
  if (!canEdit) {
    return (
      <footer className="flex shrink-0 justify-end border-t border-border px-5 py-3">
        <Button type="button" variant="outline" onClick={onClose}>
          Close
        </Button>
      </footer>
    );
  }

  const deleteControls = Boolean(onDelete);
  const { linearScopeMissing, sentryProjectsMissing, scopeMissing } = intakeFooterScope(sourceId, draft);
  const footerError = intakeFooterError(saveError, deleteError, deleteOpen, linearScopeMissing, sentryProjectsMissing);

  return (
    <>
      <footer className="flex shrink-0 flex-wrap items-center justify-between gap-3 border-t border-border px-5 py-3">
        <div className={cn("flex min-w-0 flex-1 items-center gap-2", sourceId === "github-issues" && "min-w-[7rem]")}>
          {deleteControls ? (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="hover:bg-destructive/10 hover:text-destructive dark:hover:bg-destructive/10 dark:hover:text-destructive"
              disabled={deletePending}
              onClick={() => setDeleteOpen(true)}
              data-testid="intake-source-settings-delete"
            >
              {INTAKE_SETTINGS_COPY.delete}
            </Button>
          ) : null}
          {footerError ? (
            <p className="workspace-body-text text-destructive" role="alert">
              {footerError}
            </p>
          ) : null}
        </div>
        {!historyOnly ? (
          <IntakeSaveButtons
            sourceId={sourceId}
            draft={draft}
            linearLabelsRequired={linearLabelsRequired}
            linearProjectsRequired={linearProjectsRequired}
            savePending={savePending}
            deletePending={deletePending}
            scopeMissing={scopeMissing}
            getDraft={getDraft}
            onSave={onSave}
            onClose={onClose}
          />
        ) : null}
      </footer>
      {deleteControls ? (
        <IntakeDeleteConfirmDialog
          open={deleteOpen}
          pending={deletePending}
          error={deleteError}
          onOpenChange={setDeleteOpen}
          onConfirm={onDelete}
        />
      ) : null}
    </>
  );
}

function intakeFooterScope(sourceId: LineIntakeSourceId, draft: IntakeSourceSettings) {
  const linearScopeMissing = sourceId === "linear-issues" && linearIntakeScopeMissing(draft);
  const sentryProjectsMissing = sourceId === "sentry-exceptions" && draft.sentryProjectIds.length === 0;
  const slackScopeMissing = sourceId === "slack-mentions" && slackBindingMissing(draft.slackBinding);
  return {
    linearScopeMissing,
    sentryProjectsMissing,
    scopeMissing: linearScopeMissing || sentryProjectsMissing || slackScopeMissing,
  };
}

function intakeFooterError(
  saveError: string | undefined,
  deleteError: string | undefined,
  deleteOpen: boolean,
  linearScopeMissing: boolean,
  sentryProjectsMissing: boolean,
): string | undefined {
  return (
    saveError ??
    (deleteOpen ? undefined : deleteError) ??
    (linearScopeMissing ? LINEAR_INTAKE_SETUP_COPY.teamRequired : undefined) ??
    (sentryProjectsMissing ? SENTRY_INTAKE_SETUP_COPY.projectsRequired : undefined)
  );
}

function IntakeSaveButtons({
  sourceId,
  draft,
  linearLabelsRequired,
  linearProjectsRequired,
  savePending,
  deletePending,
  scopeMissing,
  getDraft,
  onSave,
  onClose,
}: Pick<
  IntakeSourceSettingsFooterProps,
  | "sourceId"
  | "draft"
  | "linearLabelsRequired"
  | "linearProjectsRequired"
  | "savePending"
  | "deletePending"
  | "getDraft"
  | "onSave"
  | "onClose"
> & { scopeMissing: boolean }) {
  const layout = useOptionalFactoriesLayout();
  const onboarding = layout?.factory?.onboarding;
  const ownerMissing =
    onboarding?.codexSubscription &&
    !usesSubscriptionRoundRobin(onboarding) &&
    intakeSourceSupportsDefaultOwner(sourceId) &&
    !draft.defaultOwnerId;
  const labelsMissing = sourceId === "github-issues" && draft.filterByLabel && draft.labels.length === 0;
  const saveDisabled = [
    savePending,
    scopeMissing,
    labelsMissing,
    linearLabelsRequired,
    linearProjectsRequired,
    ownerMissing,
  ].some(Boolean);
  return (
    <div className="ml-auto flex shrink-0 items-center gap-3">
      {sourceId === "github-issues" ? (
        <Button type="button" variant="outline" disabled={savePending || deletePending} onClick={onClose}>
          Cancel
        </Button>
      ) : null}
      <Button
        type="button"
        disabled={saveDisabled}
        onClick={async () => {
          try {
            await onSave(normalizeIntakeSourceSettings(getDraft(), sourceId));
            onClose();
          } catch {
            // The parent supplies the actionable error message.
          }
        }}
        data-testid="intake-source-settings-save"
      >
        {savePending
          ? INTAKE_SETTINGS_COPY.saving
          : sourceId === "github-issues"
            ? "Save changes"
            : INTAKE_SETTINGS_COPY.save}
      </Button>
    </div>
  );
}

function IntakeDeleteConfirmDialog({
  open,
  pending,
  error,
  onOpenChange,
  onConfirm,
}: {
  open: boolean;
  pending: boolean;
  error?: string;
  onOpenChange: (open: boolean) => void;
  onConfirm?: () => Promise<void> | void;
}) {
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent data-testid="intake-delete-dialog">
        <AlertDialogHeader>
          <AlertDialogTitle>{INTAKE_SETTINGS_COPY.deleteTitle}</AlertDialogTitle>
          <AlertDialogDescription>{INTAKE_SETTINGS_COPY.deleteDescription}</AlertDialogDescription>
        </AlertDialogHeader>
        {error ? (
          <p className="workspace-body-text text-destructive" role="alert" data-testid="intake-delete-error">
            {error}
          </p>
        ) : null}
        <AlertDialogFooter>
          <AlertDialogCancel data-testid="intake-delete-cancel">{INTAKE_SETTINGS_COPY.deleteCancel}</AlertDialogCancel>
          <AlertDialogAction
            disabled={pending}
            onClick={(event) => {
              event.preventDefault();
              void (async () => {
                try {
                  await onConfirm?.();
                  onOpenChange(false);
                } catch {
                  // The parent supplies the actionable error message.
                }
              })();
            }}
            data-testid="intake-delete-confirm"
          >
            {INTAKE_SETTINGS_COPY.deleteConfirm}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
