import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useConnectedIntegrations, useIntegrationResources } from "@/hooks/useIntegrations";
import { useId } from "react";

export interface SlackIntakeBinding {
  integrationId: string;
  channelId: string;
}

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
      {props.value.integrationId ? <SlackChannelField {...props} /> : null}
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
        onValueChange={(integrationId) => onChange({ integrationId, channelId: "" })}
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

function SlackChannelField({ organizationId, value, onChange, disabled }: SlackIntakeBindingFieldsProps) {
  const id = useId();
  const channels = useIntegrationResources(organizationId, value.integrationId, "joined-channel");
  const channelOptions = (channels.data ?? []).flatMap((channel) =>
    channel.id ? [{ id: channel.id, name: channel.name ? `#${channel.name}` : channel.id }] : [],
  );
  return (
    <div className="space-y-2">
      <Label htmlFor={id}>Slack channel</Label>
      <Select
        value={value.channelId}
        disabled={disabled || channels.isLoading || channelOptions.length === 0}
        onValueChange={(channelId) => onChange({ ...value, channelId })}
      >
        <SelectTrigger id={id} aria-describedby={`${id}-help`} className="w-full">
          <SelectValue placeholder={channels.isLoading ? "Loading channels…" : "Select a Slack channel"} />
        </SelectTrigger>
        <SelectContent>
          {value.channelId && !channelOptions.some((channel) => channel.id === value.channelId) ? (
            <SelectItem value={value.channelId} disabled>
              {value.channelId}
            </SelectItem>
          ) : null}
          {channelOptions.map((channel) => (
            <SelectItem key={channel.id} value={channel.id}>
              {channel.name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <p id={`${id}-help`} className="text-xs text-muted-foreground">
        Invite the Slack app to the channel. Anyone who can post there can create tasks in this workspace.
      </p>
      {channels.isError ? (
        <LookupError message="SuperPlane could not load Slack channels." retry={() => void channels.refetch()} />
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

function LookupError({ message, retry }: { message: string; retry: () => void }) {
  return (
    <div className="flex items-center gap-2">
      <p role="alert" className="text-xs text-destructive">
        {message}
      </p>
      <Button type="button" variant="ghost" size="sm" onClick={retry}>
        Try again
      </Button>
    </div>
  );
}
