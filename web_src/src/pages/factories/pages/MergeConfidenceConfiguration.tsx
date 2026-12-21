import type { SuperplaneComponentsNode } from "@/api-client";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { FactoryConfigurationReadOnlyTooltip } from "../components/FactoryConfigurationNotice";
import { Button } from "@/components/ui/button";
import { ColumnAutomationFooterAction } from "./columnAutomationFooterSlot";
import { AgentRunnerSettings } from "./AgentRunnerSettings";
import { ImplementDurationDraftProvider } from "./ImplementDurationDraft";
import { MergeConfidencePublicationSettings } from "./MergeConfidencePublicationSettings";
import { MergeConfidenceCheckList } from "./MergeConfidenceCheckList";
import { MERGE_CONFIDENCE_SETTINGS_COPY } from "./mergeConfidenceCopy";
import { useMergeConfidenceSettingsDraft } from "./mergeConfidenceSettingsDraft";
import type { NodeConfigurationSave } from "./nodeConfigurationCanvas";

type ConfigurationProps = {
  agent: SuperplaneComponentsNode;
  publishing?: SuperplaneComponentsNode;
  publicationNodes?: SuperplaneComponentsNode[];
  organizationId?: string;
  factoryId?: string;
  factoryKey?: string;
  canvasId?: string;
  onSave: (update: NodeConfigurationSave) => Promise<void> | void;
  onClose: () => void;
};

export function MergeConfidenceConfiguration(
  props: ConfigurationProps & { settings?: ReturnType<typeof useMergeConfidenceSettingsDraft> },
) {
  if (props.settings) return <MergeConfidenceConfigurationView {...props} settings={props.settings} />;
  return <OwnedMergeConfidenceConfiguration {...props} />;
}

function OwnedMergeConfidenceConfiguration(props: ConfigurationProps) {
  const settings = useMergeConfidenceSettingsDraft(props.agent, props, props.publishing, props.publicationNodes);
  return <MergeConfidenceConfigurationView {...props} settings={settings} />;
}

function MergeConfidenceConfigurationView({
  settings,
  organizationId,
  factoryId,
  factoryKey,
  onSave,
  onClose,
}: ConfigurationProps & { settings: ReturnType<typeof useMergeConfidenceSettingsDraft> }) {
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  const { draft, saving, saveError } = settings;
  if (!draft) return null;
  const missingDestination = draft.publishResults && !draft.resultsBody && !draft.resultsComment;
  return (
    <ImplementDurationDraftProvider
      minutes={draft.durationMinutes}
      invalid={draft.durationInvalid}
      onChange={settings.updateDuration}
    >
      <FactoryConfigurationReadOnlyTooltip>
        <div className="flex min-h-0 flex-1 flex-col bg-background">
          <section
            aria-label="Merge confidence configuration"
            inert={saving || undefined}
            className="min-h-0 flex-1 overflow-y-auto"
            data-testid="merge-confidence-settings"
          >
            <div className="mx-auto flex w-full max-w-3xl flex-col gap-8 px-6 py-8 sm:px-10">
              <AgentRunnerSettings
                node={draft.agentBase}
                draft={draft.agentDraft}
                organizationId={organizationId}
                factoryId={factoryId}
                factoryKey={factoryKey}
                onSave={() => undefined}
                onDraftChange={settings.updateAgentDraft}
                view="implementation"
                modelDescription="The model used for each run."
                disabled={saving}
              />
              <fieldset disabled={configurationReadOnly} className="space-y-3">
                <header>
                  <h2 className="text-[15px] font-semibold text-foreground">
                    {MERGE_CONFIDENCE_SETTINGS_COPY.checksLabel}
                  </h2>
                  <p className="workspace-body-text mt-1 text-muted-foreground">
                    {MERGE_CONFIDENCE_SETTINGS_COPY.checksHelper}
                  </p>
                </header>
                <MergeConfidenceCheckList
                  checks={draft.checks}
                  onToggle={settings.updateChecks}
                  idPrefix="merge-confidence-check"
                  disabled={saving}
                />
              </fieldset>
              <fieldset disabled={configurationReadOnly} className="flex min-w-0 flex-col gap-8 border-0 p-0">
                <MergeConfidencePublicationSettings settings={settings} />
              </fieldset>
            </div>
          </section>
          <ColumnAutomationFooterAction>
            {saveError ? (
              <p className="workspace-body-text mr-auto text-destructive" role="alert">
                {saveError}
              </p>
            ) : null}
            <FactoryConfigurationReadOnlyTooltip>
              <Button
                type="button"
                disabled={
                  configurationReadOnly ||
                  saving ||
                  settings.checkingPRCheck ||
                  draft.durationInvalid ||
                  missingDestination
                }
                onClick={() => void settings.save(onSave, onClose)}
                data-testid="merge-confidence-settings-save"
              >
                {saving ? MERGE_CONFIDENCE_SETTINGS_COPY.saving : MERGE_CONFIDENCE_SETTINGS_COPY.save}
              </Button>
            </FactoryConfigurationReadOnlyTooltip>
          </ColumnAutomationFooterAction>
        </div>
      </FactoryConfigurationReadOnlyTooltip>
    </ImplementDurationDraftProvider>
  );
}
