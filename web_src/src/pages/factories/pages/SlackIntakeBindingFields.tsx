import { Button } from "@/components/ui/button";
import { MultiCombobox, MultiComboboxLabel } from "@/components/MultiCombobox/multi-combobox";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useConnectedIntegrations, useIntegrationResources } from "@/hooks/useIntegrations";
import { useId } from "react";
import { IntakeSettingsRadioOption } from "./IntakeSettingsRadioOption";
import type { SlackIntakeBinding } from "./slackIntakeScope";

interface SlackIntakeBindingFieldsProps {
  organizationId: string;
  value: SlackIntakeBinding;
  onChange: (value: SlackIntakeBinding) => void;
  disabled?: boolean;
  onConnect?: () => void;
}

export function SlackIntakeBindingFields(props: SlackIntakeBindingFieldsProps) {
  return (
    <div className="space-y-4">
      <SlackConnectionField {...props} />
      {props.value.integrationId ? <SlackChannelScopeField {...props} /> : null}
    </div>
  );
}

function SlackConnectionField({ organizationId, value, onChange, disabled, onConnect }: SlackIntakeBindingFieldsProps) {
  const id = useId();
  const connections = useConnectedIntegrations(organizationId);
  const ready = (connections.data ?? []).flatMap((integration) => {
    const metadata = integration.metadata;
    return metadata?.id && metadata.integrationName === "slack" && integration.status?.state === "ready"
      ? [{ id: metadata.id, name: metadata.name || "Slack" }]
      : [];
  });
  return (
    <div className="space-y-2">
      <Label htmlFor={id}>Slack connection</Label>
      <Select
        value={value.integrationId}
        disabled={disabled || connections.isLoading || ready.length === 0}
        onValueChange={(integrationId) => onChange({ ...value, integrationId, channelIds: [] })}
      >
        <SelectTrigger id={id} className="w-full">
          <SelectValue placeholder={connections.isLoading ? "Loading connections…" : "Select a Slack connection"} />
        </SelectTrigger>
        <SelectContent>
          {value.integrationId && !ready.some((connection) => connection.id === value.integrationId) ? (
            <SelectItem value={value.integrationId} disabled>
              Selected Slack connection
            </SelectItem>
          ) : null}
          {ready.map((connection) => (
            <SelectItem key={connection.id} value={connection.id}>
              {connection.name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {connections.isError ? (
        <LookupError message="SuperPlane could not load Slack connections." retry={() => void connections.refetch()} />
      ) : null}
      {onConnect && !connections.isLoading ? (
        <Button type="button" variant="outline" size="sm" disabled={disabled} onClick={onConnect}>
          Connect Slack
        </Button>
      ) : null}
    </div>
  );
}

function SlackChannelScopeField(props: SlackIntakeBindingFieldsProps) {
  const id = useId();
  const { value, onChange, disabled } = props;
  return (
    <fieldset className="min-w-0 space-y-2">
      <legend className="mb-2 text-sm font-medium">Channel scope</legend>
      <div className="grid grid-cols-2 gap-2">
        <IntakeSettingsRadioOption
          name={id}
          value="selected"
          title="Selected channels"
          checked={!value.allChannels}
          disabled={disabled}
          onChange={() => onChange({ ...value, allChannels: false })}
        />
        <IntakeSettingsRadioOption
          name={id}
          value="all"
          title="All channels"
          checked={value.allChannels}
          disabled={disabled}
          onChange={() => onChange({ ...value, allChannels: true })}
        />
      </div>
      {value.allChannels ? (
        <p className="text-xs text-muted-foreground">
          This includes future channels where Slack delivers mentions to the app. Invite the app to each channel you
          want to use.
        </p>
      ) : (
        <SlackChannelField key={value.integrationId} {...props} />
      )}
      <p className="text-xs text-muted-foreground">Anyone who can post in these channels can create tasks.</p>
    </fieldset>
  );
}

function SlackChannelField({ organizationId, value, onChange, disabled }: SlackIntakeBindingFieldsProps) {
  const channels = useIntegrationResources(organizationId, value.integrationId, "joined-channel");
  const channelOptions = (channels.data ?? []).flatMap((channel) =>
    channel.id ? [{ id: channel.id, name: channel.name ? `#${channel.name}` : channel.id }] : [],
  );
  const names = new Map(channelOptions.map(({ id, name }) => [id, name]));
  return (
    <div className="space-y-2">
      <MultiCombobox
        inline
        aria-label="Search channels"
        placeholder={channels.isLoading ? "Loading channels…" : "Search channels"}
        options={channelOptions}
        value={value.channelIds.map((id) => ({ id, name: names.get(id) ?? id }))}
        displayValue={(channel) => channel.name}
        filter={(channel, query) => channel.name.toLowerCase().includes(query.trim().toLowerCase())}
        disabled={disabled || (channelOptions.length === 0 && value.channelIds.length === 0)}
        onChange={(selected) => onChange({ ...value, channelIds: selected.map((channel) => channel.id) })}
      >
        {(channel) => <MultiComboboxLabel>{channel.name}</MultiComboboxLabel>}
      </MultiCombobox>
      <p className="text-xs text-muted-foreground">Invite the Slack app to a channel, then refresh the list.</p>
      {channels.isError ? (
        <LookupError
          message="SuperPlane could not load Slack channels."
          retry={() => void channels.refetch()}
          disabled={disabled}
        />
      ) : (
        <div className="flex items-center gap-2">
          {channels.isSuccess && channelOptions.length === 0 ? (
            <p className="text-xs text-muted-foreground">The Slack app has not joined any channels.</p>
          ) : null}
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={disabled || channels.isFetching}
            onClick={() => void channels.refetch()}
          >
            Refresh channels
          </Button>
        </div>
      )}
    </div>
  );
}

function LookupError({ message, retry, disabled }: { message: string; retry: () => void; disabled?: boolean }) {
  return (
    <div className="flex items-center gap-2">
      <p role="alert" className="text-xs text-destructive">
        {message}
      </p>
      <Button type="button" variant="ghost" size="sm" onClick={retry} disabled={disabled}>
        Try again
      </Button>
    </div>
  );
}
