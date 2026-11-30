import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { getIntegrationTypeDisplayName } from "@/lib/integrationDisplayName";
import { cn } from "@/lib/utils";
import { sortConnectedIntegrationsByType } from "@/lib/sortConnectedIntegrations";
import { IntegrationCreateDialog } from "@/ui/IntegrationCreateDialog";
import { IntegrationIcon } from "@/ui/componentSidebar/integrationIcons";
import { ArrowLeft, Check, TriangleAlert } from "lucide-react";

import {
  checksHandlerIntegrationRows,
  hasSelectedSuggestedIntegration,
  isChecksHandlerCIIntegration,
  type ChecksHandlerIntegrationRow,
} from "./checksPRFeedbackSetup";
import { ChecksPRFeedbackSetupPreview } from "./ChecksPRFeedbackSetupPreview";
import { StatusCheckPicker } from "./StatusCheckPicker";
import { factoryPageTitleClassName } from "./factoryPageLayoutStyles";
import { PRFeedbackSetupWizardShell } from "./PRFeedbackSetupWizardChrome";
import {
  integrationDefinitionLabel,
  useChecksPRFeedbackSetup,
  type ChecksPRFeedbackSetupModel,
} from "./useChecksPRFeedbackSetup";
import { PR_FEEDBACK_SETTINGS_COPY, toggleUniqueString, type PRFeedbackSource } from "./prFeedbackSettingsModel";
import { writeDeferredWorkspaceNextStep } from "./workspaceNextStepDeferral";

interface ChecksPRFeedbackSetupDialogProps {
  organizationId: string;
  factoryId: string;
  githubIntegrationId: string;
  repository: string;
  source: PRFeedbackSource;
  onClose: () => void;
  onCreated: (handlerId: string) => void;
}

export function ChecksPRFeedbackSetupDialog(props: ChecksPRFeedbackSetupDialogProps) {
  const setup = useChecksPRFeedbackSetup(
    props.organizationId,
    props.factoryId,
    props.githubIntegrationId,
    props.repository,
  );

  return (
    <>
      {setup.connectName ? null : (
        <PRFeedbackSetupWizardShell
          testId="checks-pr-feedback-setup"
          preview={
            <ChecksPRFeedbackSetupPreview
              step={setup.step}
              catalog={setup.catalog}
              selectedNames={setup.checkNames}
              catalogEmpty={setup.catalogEmpty}
              maximumAttempts={setup.maximumAttempts}
              toolsAccess={setup.toolsAccess}
              suggestedNames={setup.suggestedNames}
              runnerIntegrationIds={setup.runnerIntegrationIds}
              connected={setup.connected}
            />
          }
        >
          <SetupHeader
            step={setup.step}
            catalogEmpty={setup.catalogEmpty}
            toolsAccess={setup.toolsAccess}
            onBack={() => {
              if (setup.step === "tools") {
                setup.setStep("checks");
                return;
              }
              props.onClose();
            }}
          />
          <div>
            <SetupStepBody setup={setup} />
            {setup.error ? (
              <p className="workspace-body-text mt-4 text-destructive" role="alert">
                {setup.error}
              </p>
            ) : null}
          </div>
          <div className="space-y-3">
            {setup.step === "tools" ? <ToolsAccessWarning warning={toolsAccessWarning(setup)} /> : null}
            <SetupFooter
              setup={setup}
              factoryId={props.factoryId}
              source={props.source}
              onClose={props.onClose}
              onCreated={props.onCreated}
            />
          </div>
        </PRFeedbackSetupWizardShell>
      )}
      <IntegrationCreateDialog
        open={Boolean(setup.connectName)}
        onOpenChange={(next) => {
          if (!next) {
            setup.setConnectName(null);
          }
        }}
        integrationDefinition={setup.connectDefinition}
        organizationId={props.organizationId}
        onCreateIntegration={async (payload) => {
          const response = await setup.createIntegration.mutateAsync(payload);
          return response.data;
        }}
        onReset={setup.createIntegration.reset}
        defaultName={integrationDefinitionLabel(setup.connectDefinition)}
        existingIntegrationNames={setup.existingNames}
        onCreated={(integrationId) => {
          setup.setRunnerIntegrationIds((current) =>
            current.includes(integrationId) ? current : [...current, integrationId],
          );
          setup.setConnectName(null);
          void setup.connectedQuery?.refetch?.();
        }}
      />
    </>
  );
}

function SetupHeader({
  step,
  catalogEmpty,
  toolsAccess,
  onBack,
}: {
  step: "checks" | "tools";
  catalogEmpty: boolean;
  toolsAccess: ChecksPRFeedbackSetupModel["toolsAccess"];
  onBack: () => void;
}) {
  const stepTitle =
    step === "checks"
      ? PR_FEEDBACK_SETTINGS_COPY.wizardStepWhichChecks
      : PR_FEEDBACK_SETTINGS_COPY.wizardStepWhichTools;

  return (
    <header className="text-left">
      <button
        type="button"
        className="mb-6 inline-flex items-center gap-1.5 text-[13px] text-muted-foreground hover:text-foreground"
        onClick={onBack}
        data-testid="checks-setup-back"
      >
        <ArrowLeft className="size-4 shrink-0" aria-hidden />
        <span>
          {step === "tools" ? PR_FEEDBACK_SETTINGS_COPY.wizardBack : PR_FEEDBACK_SETTINGS_COPY.wizardBackToBoard}
        </span>
      </button>
      <h1 className={factoryPageTitleClassName}>{stepTitle}</h1>
      <SetupHeaderHelper step={step} catalogEmpty={catalogEmpty} toolsAccess={toolsAccess} />
    </header>
  );
}

function SetupHeaderHelper({
  step,
  catalogEmpty,
  toolsAccess,
}: {
  step: "checks" | "tools";
  catalogEmpty: boolean;
  toolsAccess: ChecksPRFeedbackSetupModel["toolsAccess"];
}) {
  if (step === "checks") {
    if (catalogEmpty) {
      return null;
    }
    return (
      <p className="workspace-body-text mt-2 text-muted-foreground">{PR_FEEDBACK_SETTINGS_COPY.checkNamesHelper}</p>
    );
  }
  if (toolsAccess === "github-actions") {
    return (
      <p className="workspace-body-text mt-2 text-muted-foreground" data-testid="checks-setup-tools-github-actions">
        {PR_FEEDBACK_SETTINGS_COPY.wizardToolsGitHubActions}
      </p>
    );
  }
  if (toolsAccess === "none") {
    return (
      <p className="workspace-body-text mt-2 text-muted-foreground" data-testid="checks-setup-tools-no-access">
        {PR_FEEDBACK_SETTINGS_COPY.wizardToolsNoAccess}
      </p>
    );
  }
  return null;
}

function MaximumAttemptsField({ value, onChange }: { value: number; onChange: (value: number) => void }) {
  return (
    <section className="space-y-6">
      <div>
        <h2 className={factoryPageTitleClassName}>
          <label htmlFor="checks-setup-maximum-attempts">{PR_FEEDBACK_SETTINGS_COPY.wizardMaximumAttempts}</label>
        </h2>
        <p className="workspace-body-text mt-2 text-muted-foreground">
          {PR_FEEDBACK_SETTINGS_COPY.maximumAttemptsHelper}
        </p>
      </div>
      <Input
        id="checks-setup-maximum-attempts"
        type="number"
        min={1}
        max={10}
        step={1}
        value={String(value)}
        onChange={(event) => onChange(Number(event.target.value))}
        data-testid="checks-setup-maximum-attempts"
      />
    </section>
  );
}

function EmptyChecksMessage() {
  return (
    <div className="workspace-body-text space-y-2 text-muted-foreground" data-testid="checks-setup-empty">
      <p>{PR_FEEDBACK_SETTINGS_COPY.wizardChecksEmpty}</p>
      <p>{PR_FEEDBACK_SETTINGS_COPY.wizardChecksEmptyDetail}</p>
    </div>
  );
}

function SetupStepBody({ setup }: { setup: ChecksPRFeedbackSetupModel }) {
  if (setup.step === "checks") {
    if (setup.catalogEmpty) {
      return <EmptyChecksMessage />;
    }
    return (
      <fieldset disabled={setup.isManaged} className="space-y-6">
        <StatusCheckPicker
          names={setup.checkNames}
          catalog={setup.catalog}
          loading={setup.catalogLoading}
          loadError={setup.catalogQuery.isError}
          onToggle={setup.toggleCheckName}
          hideHeading
        />
        {setup.catalog.length > 0 ? (
          <MaximumAttemptsField value={setup.maximumAttempts} onChange={setup.setMaximumAttempts} />
        ) : null}
      </fieldset>
    );
  }
  if (setup.toolsAccess === "suggested") {
    return <ToolsStep setup={setup} />;
  }
  return null;
}

function ToolsStep({ setup }: { setup: ChecksPRFeedbackSetupModel }) {
  const ready = sortConnectedIntegrationsByType(
    (setup.connected ?? []).filter(
      (integration) =>
        integration.status?.state === "ready" &&
        integration.metadata?.id &&
        isChecksHandlerCIIntegration(integration.metadata.integrationName),
    ),
  );
  const suggested = setup.available.filter((integration) => setup.suggestedNames.includes(integration.name ?? ""));

  return (
    <div className="space-y-5">
      {suggested.length > 0 ? (
        <IntegrationChoiceList
          description={[
            PR_FEEDBACK_SETTINGS_COPY.wizardSuggestedHelper,
            PR_FEEDBACK_SETTINGS_COPY.wizardSuggestedHelperDetail,
          ]}
          definitions={suggested}
          ready={ready}
          selectedIds={setup.runnerIntegrationIds}
          onToggle={setup.setRunnerIntegrationIds}
          onConnect={setup.setConnectName}
          disabled={setup.isManaged}
        />
      ) : null}
      {setup.usesGitHubActions ? (
        <p className="workspace-body-text text-muted-foreground" data-testid="checks-setup-tools-github-actions">
          {PR_FEEDBACK_SETTINGS_COPY.wizardToolsGitHubActionsNote}
        </p>
      ) : null}
    </div>
  );
}

type ToolsAccessWarningContent = { testId: string; lines: string[] };

function toolsAccessWarning(setup: ChecksPRFeedbackSetupModel): ToolsAccessWarningContent | null {
  if (setup.suggestedNames.length === 0) {
    return null;
  }
  const ready = (setup.connected ?? []).filter(
    (integration) =>
      integration.status?.state === "ready" &&
      integration.metadata?.id &&
      isChecksHandlerCIIntegration(integration.metadata.integrationName),
  );
  if (hasSelectedSuggestedIntegration(setup.suggestedNames, setup.runnerIntegrationIds, ready)) {
    return null;
  }
  return {
    testId: "checks-setup-tools-unselected",
    lines: [PR_FEEDBACK_SETTINGS_COPY.wizardToolsUnselected, PR_FEEDBACK_SETTINGS_COPY.wizardToolsUnselectedDetail],
  };
}

function ToolsAccessWarning({ warning }: { warning: ToolsAccessWarningContent | null }) {
  if (!warning) {
    return null;
  }
  return (
    <div
      role="status"
      className="flex items-start gap-2 rounded-md bg-amber-50/70 px-3 py-2.5 dark:bg-amber-950/25"
      data-testid={warning.testId}
    >
      <TriangleAlert className="mt-0.5 size-3.5 shrink-0 text-amber-700 dark:text-amber-300" aria-hidden />
      <div className="workspace-body-text space-y-1 text-muted-foreground">
        {warning.lines.map((line) => (
          <p key={line}>{line}</p>
        ))}
      </div>
    </div>
  );
}

function IntegrationChoiceList({
  description,
  definitions,
  ready,
  selectedIds,
  onToggle,
  onConnect,
  disabled,
}: {
  description?: string[];
  definitions: Array<{ name?: string; label?: string }>;
  ready: Array<{ metadata?: { id?: string; name?: string; integrationName?: string } }>;
  selectedIds: string[];
  onToggle: (ids: string[]) => void;
  onConnect: (name: string) => void;
  disabled: boolean;
}) {
  const labeled = definitions.map((definition) => ({
    name: definition.name,
    label: getIntegrationTypeDisplayName(definition.label, definition.name ?? ""),
  }));
  const rows = checksHandlerIntegrationRows(labeled, ready);
  const lines = description?.filter((line) => line.trim()) ?? [];

  return (
    <section>
      {lines.length > 0 ? (
        <div className="workspace-body-text space-y-1 text-muted-foreground">
          {lines.map((line) => (
            <p key={line}>{line}</p>
          ))}
        </div>
      ) : null}
      <div className={cn("rounded-lg border border-border", lines.length > 0 && "mt-5")}>
        <ul className="divide-y divide-border">
          {rows.map((row) => (
            <IntegrationChoiceRow
              key={row.instanceId ?? row.type}
              row={row}
              selected={Boolean(row.instanceId && selectedIds.includes(row.instanceId))}
              disabled={disabled}
              onToggle={() => {
                if (!row.instanceId) {
                  return;
                }
                onToggle(toggleUniqueString(selectedIds, row.instanceId));
              }}
              onConnect={() => onConnect(row.type)}
            />
          ))}
        </ul>
      </div>
    </section>
  );
}

function IntegrationChoiceRow({
  row,
  selected,
  onToggle,
  onConnect,
  disabled,
}: {
  row: ChecksHandlerIntegrationRow;
  selected: boolean;
  onToggle: () => void;
  onConnect: () => void;
  disabled: boolean;
}) {
  const selectable = Boolean(row.instanceId);

  return (
    <li>
      <div className={cn("flex w-full items-center gap-2 pr-3", selected ? "bg-accent/50" : "hover:bg-accent/30")}>
        <button
          type="button"
          role={selectable ? "option" : undefined}
          aria-selected={selectable ? selected : undefined}
          disabled={disabled || !selectable}
          onClick={onToggle}
          className="flex min-w-0 flex-1 items-center gap-3 px-3 py-2.5 text-left disabled:cursor-default disabled:opacity-100"
          data-testid={row.instanceId ? `checks-setup-integration-${row.instanceId}` : `checks-setup-type-${row.type}`}
        >
          <IntegrationIcon integrationName={row.type} className="size-4 shrink-0" size={16} />
          <span className="min-w-0 flex-1 truncate text-[13px] font-medium">{row.displayName}</span>
        </button>
        {selectable ? null : (
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={onConnect}
            data-testid={`checks-setup-connect-${row.type}`}
          >
            {PR_FEEDBACK_SETTINGS_COPY.wizardConnect}
          </Button>
        )}
        <span className="flex size-3.5 shrink-0 items-center justify-center">
          {selected ? <Check className="size-3.5 text-foreground" strokeWidth={2.5} aria-hidden /> : null}
        </span>
      </div>
    </li>
  );
}

function SetupFooter({
  setup,
  factoryId,
  source,
  onClose,
  onCreated,
}: {
  setup: ChecksPRFeedbackSetupModel;
  factoryId: string;
  source: PRFeedbackSource;
  onClose: () => void;
  onCreated: (handlerId: string) => void;
}) {
  if (setup.step === "checks" && setup.catalogEmpty) {
    return (
      <footer className="flex items-center justify-end gap-3 pt-2">
        <Button
          type="button"
          onClick={() => {
            writeDeferredWorkspaceNextStep(factoryId, "pr-checks-handler");
            onClose();
          }}
          data-testid="checks-setup-finish"
        >
          {PR_FEEDBACK_SETTINGS_COPY.wizardFinish}
        </Button>
      </footer>
    );
  }

  if (setup.step === "checks") {
    return (
      <footer className="flex items-center justify-end gap-3 pt-2">
        <Button
          type="button"
          disabled={!setup.canContinue}
          onClick={() => setup.setStep("tools")}
          data-testid="checks-setup-continue"
        >
          {PR_FEEDBACK_SETTINGS_COPY.wizardContinue}
        </Button>
      </footer>
    );
  }

  return (
    <footer className="flex items-center justify-end gap-3 pt-2">
      <Button
        type="button"
        disabled={setup.isManaged || setup.createHandler.isPending}
        onClick={() => {
          void setup.finish(source).then((handler) => {
            if (handler?.id) {
              onCreated(handler.id);
              onClose();
            }
          });
        }}
        data-testid="checks-setup-finish"
      >
        {setup.createHandler.isPending
          ? PR_FEEDBACK_SETTINGS_COPY.wizardFinishing
          : PR_FEEDBACK_SETTINGS_COPY.wizardFinish}
      </Button>
    </footer>
  );
}
