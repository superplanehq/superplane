import { isCodexActionCancelled } from "../codex/codexActionContext";
import { useIntakeOwnerDraft } from "./useIntakeOwnerDraft";
import { IntakeSetupDefaultOwner } from "./IntakeDefaultOwnerField";
import { Button } from "@/components/ui/button";
import { useFactoryGitHubHost } from "@/hooks/useFactoryGitHubHost";
import {
  useCreateFactoryIntake,
  useImportFactoryIntakeItem,
  useUpdateFactoryIntake,
} from "@/hooks/useFactoryIntakeData";
import { getApiErrorMessage } from "@/lib/errors";
import { useState, useRef, type Dispatch, type SetStateAction } from "react";
import { useFactoryConfigurationPolicy } from "@/hooks/useFactoryConfigurationPolicy";
import { FactoryConfigurationNotice } from "../components/FactoryConfigurationNotice";

import { DependabotIntakeFilterFields } from "./DependabotIntakeFilterFields";
import { DependabotIntakeImportStep } from "./DependabotIntakeImportStep";
import { DEPENDABOT_INTAKE_SETUP_COPY } from "./dependabotIntakeSetupCopy";
import {
  DEFAULT_GITHUB_INTAKE_SETTINGS,
  normalizeDependabotSeverities,
  type IntakeSourceSettings,
} from "./intakeSourceSettingsModel";
import { FirstRunHeading, FirstRunShell } from "./onboarding/first-run/FirstRunShell";

interface DependabotIntakeSetupDialogProps {
  organizationId: string;
  factoryId: string;
  repository: string;
  setupReady: boolean;
  onClose: () => void;
  onCreated: () => void;
}

const STEP_COUNT = 2;

/**
 * Two steps: choose alert filters, then pick packages to import. The intake is
 * created only when the user finishes step two. Until then nothing listens
 * for Dependabot alerts.
 */
export function DependabotIntakeSetupDialog(props: DependabotIntakeSetupDialogProps) {
  const { isManaged, reason } = useFactoryConfigurationPolicy();
  const [settings, setSettings] = useState<IntakeSourceSettings>({
    ...DEFAULT_GITHUB_INTAKE_SETTINGS,
    name: "Dependabot alerts",
  });
  const createdIntakeId = useRef<string | undefined>(undefined);
  const importedIds = useRef(new Set<string>());
  const [step, setStep] = useState(0);
  const [importBusy, setImportBusy] = useState(false);
  const [importProgress, setImportProgress] = useState<{ done: number; total: number }>();
  const [error, setError] = useState<string>();
  const createIntake = useCreateFactoryIntake(props.organizationId, props.factoryId);
  const owner = useIntakeOwnerDraft(props.organizationId, props.factoryId);
  const updateIntake = useUpdateFactoryIntake(props.organizationId, props.factoryId);
  const importItem = useImportFactoryIntakeItem(props.organizationId, props.factoryId);
  const repository = props.repository || DEPENDABOT_INTAKE_SETUP_COPY.repositoryFallback;
  const githubHost = useFactoryGitHubHost();
  const dependabotSeverities = normalizeDependabotSeverities(settings.dependabotSeverities);

  const finishWizard = async (packageIds: string[]) => {
    if (isManaged) {
      setError(reason);
      return;
    }
    setError(undefined);
    setImportBusy(true);
    try {
      const intakeSettings = { dependabotSeverities, ...owner.settings() };
      const existingIntakeId = createdIntakeId.current;
      if (existingIntakeId) {
        // A retry can follow changed filters or owner. Save them before importing.
        await updateIntake.mutateAsync({ intakeId: existingIntakeId, settings: intakeSettings });
      }
      const intake = existingIntakeId
        ? { id: existingIntakeId }
        : await createIntake.mutateAsync({
            source: "SOURCE_DEPENDABOT_ALERTS",
            settings: intakeSettings,
            skipInitialImport: true,
          });
      if (!intake.id) {
        props.onCreated();
        return;
      }
      createdIntakeId.current = intake.id;
      await importPackages({
        intakeId: intake.id,
        packageIds,
        importedIds: importedIds.current,
        importItem: importItem.mutateAsync,
        onProgress: setImportProgress,
      });
      props.onCreated();
    } catch (cause) {
      if (isCodexActionCancelled(cause)) return;
      setError(getApiErrorMessage(cause, DEPENDABOT_INTAKE_SETUP_COPY.createError));
    } finally {
      setImportProgress(undefined);
      setImportBusy(false);
    }
  };

  return (
    <FirstRunShell
      testId="dependabot-intake-setup"
      busy={importBusy}
      chrome={{ stepIndex: step, stepCount: STEP_COUNT, onBack: step === 1 ? () => setStep(0) : props.onClose }}
      sphere={{
        testId: "dependabot-intake-setup-sphere",
        level: step === 1 ? 0.82 : 0.58,
        caption: step === 1 ? DEPENDABOT_INTAKE_SETUP_COPY.import.caption : "Awaiting alert settings",
        leftChip: { label: "Discover", value: "Dependabot alerts", tone: "ghost" },
      }}
    >
      <FactoryConfigurationNotice />
      {step === 1 ? (
        <fieldset disabled={isManaged}>
          <DependabotIntakeImportStep
            organizationId={props.organizationId}
            factoryId={props.factoryId}
            repository={repository}
            githubHost={githubHost}
            dependabotSeverities={dependabotSeverities}
            importProgress={importProgress}
            error={error}
            onSkip={() => void finishWizard([])}
            onChangeFilters={() => setStep(0)}
            onImportSelected={(ids) => void finishWizard(ids)}
          />
        </fieldset>
      ) : (
        <>
          <FirstRunHeading headline={DEPENDABOT_INTAKE_SETUP_COPY.pageTitle}>
            <p className="text-[15px] leading-6 text-muted-foreground">
              {DEPENDABOT_INTAKE_SETUP_COPY.helper(repository)}
            </p>
          </FirstRunHeading>

          <div className="mt-8 space-y-4">
            <fieldset disabled={isManaged} className="space-y-4">
              <DependabotFilterCard repository={repository} settings={settings} onSettingsChange={setSettings} />

              <IntakeSetupDefaultOwner owner={owner} />
              {!props.setupReady ? (
                <p className="workspace-body-text text-destructive" role="alert">
                  {DEPENDABOT_INTAKE_SETUP_COPY.setupRequired}
                </p>
              ) : null}

              <Button
                type="button"
                className="w-full"
                disabled={isManaged || !props.setupReady || (owner.required && !owner.value)}
                onClick={() => setStep(1)}
                data-testid="dependabot-setup-finish"
              >
                {DEPENDABOT_INTAKE_SETUP_COPY.continue}
              </Button>
            </fieldset>
          </div>
        </>
      )}
    </FirstRunShell>
  );
}

interface ImportPackagesInput {
  intakeId: string;
  packageIds: string[];
  importedIds: Set<string>;
  importItem: (input: { intakeId: string; itemId: string }) => Promise<unknown>;
  onProgress: (progress: { done: number; total: number }) => void;
}

// Skips packages that an earlier attempt already imported, so a retry does not duplicate work orders.
async function importPackages(input: ImportPackagesInput) {
  for (const [index, itemId] of input.packageIds.entries()) {
    input.onProgress({ done: index, total: input.packageIds.length });
    if (input.importedIds.has(itemId)) continue;
    await input.importItem({ intakeId: input.intakeId, itemId });
    input.importedIds.add(itemId);
  }
}

interface DependabotFilterCardProps {
  repository: string;
  settings: IntakeSourceSettings;
  onSettingsChange: Dispatch<SetStateAction<IntakeSourceSettings>>;
}

function DependabotFilterCard(props: DependabotFilterCardProps) {
  return (
    <div className="space-y-5 rounded-xl border border-border bg-card px-4 py-4 text-left">
      <DependabotRepository value={props.repository} />
      <DependabotIntakeFilterFields
        sourceId="dependabot-alerts"
        settings={props.settings}
        onSettingsChange={props.onSettingsChange}
      />
    </div>
  );
}

function DependabotRepository({ value }: { value: string }) {
  return (
    <div>
      <p className="text-[13px] font-medium">{DEPENDABOT_INTAKE_SETUP_COPY.repositorySection}</p>
      <p className="mt-1 text-[13px] text-muted-foreground" data-testid="dependabot-setup-repository">
        {value}
      </p>
    </div>
  );
}
