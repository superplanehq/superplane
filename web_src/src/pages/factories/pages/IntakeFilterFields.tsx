import type { Dispatch, SetStateAction } from "react";
import { SlackIntakeBindingFields } from "./SlackIntakeBindingFields";
import { DependabotIntakeFilterFields } from "./DependabotIntakeFilterFields";
import { DatadogIntakeFilterFields } from "./DatadogIntakeFilterFields";
import { LinearIntakeFilterFields } from "./LinearIntakeFilterFields";
import { GitHubIntakeFilterFields } from "./GitHubIntakeFilterFields";
import { JiraIntakeFilterFields } from "./JiraIntakeFilterFields";
import { SentryIntakeFilterFields } from "./SentryIntakeFilterFields";
import { WebhookIntakeFilterFields } from "./WebhookIntakeFilterFields";
import type { IntakeSourceSettings } from "./intakeSourceSettingsModel";
import type { LineIntakeSourceId } from "./lineIntakeModel";
import type { LinearFilterChoices } from "./linearIntakeScope";

export type IntakeFilterFieldsProps = {
  sourceId: LineIntakeSourceId;
  organizationId?: string;
  integrationId?: string;
  resourceId?: string;
  labelOptions?: string[];
  labelOptionsLoading?: boolean;
  draft: IntakeSourceSettings;
  linearFilterChoices: LinearFilterChoices;
  onLinearFilterChoicesChange: (choices: LinearFilterChoices) => void;
  canEdit: boolean;
  onDraftChange: Dispatch<SetStateAction<IntakeSourceSettings>>;
};

export function IntakeFilterFields({
  sourceId,
  draft,
  onDraftChange,
  organizationId,
  integrationId,
  resourceId,
  labelOptions,
  labelOptionsLoading,
  canEdit,
  linearFilterChoices,
  onLinearFilterChoicesChange,
}: IntakeFilterFieldsProps) {
  if (sourceId === "sentry-exceptions") {
    return (
      <SentryIntakeFilterFields
        disabled={!canEdit}
        sourceId={sourceId}
        settings={draft}
        onSettingsChange={onDraftChange}
        organizationId={organizationId}
        integrationId={integrationId}
      />
    );
  }
  if (sourceId === "slack-mentions" && organizationId) {
    return (
      <SlackIntakeBindingFields
        organizationId={organizationId}
        disabled={!canEdit}
        value={{ integrationId: draft.slackIntegrationId, channelId: draft.slackChannelId }}
        onChange={({ integrationId, channelId }) =>
          onDraftChange((current) => ({ ...current, slackIntegrationId: integrationId, slackChannelId: channelId }))
        }
      />
    );
  }
  if (sourceId === "datadog") {
    return (
      <DatadogIntakeFilterFields
        disabled={!canEdit}
        sourceId={sourceId}
        settings={draft}
        onSettingsChange={onDraftChange}
        organizationId={organizationId}
        integrationId={integrationId}
        resourceId={resourceId}
      />
    );
  }
  return (
    <fieldset disabled={!canEdit} className="flex min-w-0 flex-col gap-6 border-0 p-0">
      <GitHubIntakeFilterFields
        sourceId={sourceId}
        settings={draft}
        onSettingsChange={onDraftChange}
        labelOptions={labelOptions}
        labelOptionsLoading={labelOptionsLoading}
        disabled={!canEdit}
      />
      <JiraIntakeFilterFields
        sourceId={sourceId}
        settings={draft}
        onSettingsChange={onDraftChange}
        organizationId={organizationId}
        integrationId={integrationId}
        projectId={resourceId}
      />

      <DependabotIntakeFilterFields sourceId={sourceId} settings={draft} onSettingsChange={onDraftChange} />

      <LinearIntakeFilterFields
        sourceId={sourceId}
        settings={draft}
        onSettingsChange={onDraftChange}
        organizationId={organizationId}
        integrationId={integrationId}
        filterChoices={linearFilterChoices}
        onFilterChoicesChange={onLinearFilterChoicesChange}
      />
      <WebhookIntakeFilterFields
        sourceId={sourceId}
        settings={draft}
        onSettingsChange={onDraftChange}
        organizationId={organizationId}
        disabled={!canEdit}
      />
    </fieldset>
  );
}
