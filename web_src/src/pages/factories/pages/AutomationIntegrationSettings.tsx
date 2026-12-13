import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Label } from "@/components/ui/label";
import { useConnectedIntegrations } from "@/hooks/useIntegrations";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { useId } from "react";
import { integrationProviders, type AutomationIntegrationBindings } from "../lib/customAutomationIntegrations";

type Connection = { id: string; name: string };

function IntegrationConnectionSelect({
  label,
  connections,
  selected,
  disabled,
  onChange,
}: {
  label: string;
  connections: Connection[];
  selected?: string;
  disabled: boolean;
  onChange: (name: string | undefined) => void;
}) {
  const id = useId();
  const selectedConnection = connections.find((connection) => connection.name === selected);
  const missing = selected && !selectedConnection;
  return (
    <div className="space-y-2">
      <Label htmlFor={id}>{label} connection</Label>
      <Select
        disabled={disabled}
        value={selectedConnection?.id ?? (selected ? "__missing__" : "__none__")}
        onValueChange={(connectionId) =>
          onChange(connections.find((connection) => connection.id === connectionId)?.name)
        }
      >
        <SelectTrigger id={id}>
          <SelectValue placeholder="Select a connection" />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="__none__">No connection</SelectItem>
          {missing && (
            <SelectItem value="__missing__" disabled>
              {selected} (unavailable)
            </SelectItem>
          )}
          {connections.map((connection) => (
            <SelectItem key={connection.id} value={connection.id}>
              {connection.name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  );
}

export function AutomationIntegrationSettings({
  organizationId,
  value,
  onChange,
}: {
  organizationId: string;
  value?: AutomationIntegrationBindings;
  onChange: (value: AutomationIntegrationBindings | undefined) => void;
}) {
  const connections = useConnectedIntegrations(organizationId);
  const readOnly = useFactoryConfigurationReadOnly();
  return (
    <section className="space-y-4 border-t p-6">
      <div>
        <h3 className="font-medium">Integrations</h3>
        <p className="text-sm text-muted-foreground">
          Select connections for JavaScript, Bash, and MCP. Each connection enables the actions that its permissions
          allow.
        </p>
      </div>
      {connections.isError && (
        <p role="alert" className="text-sm text-destructive">
          SuperPlane could not load the organization connections.
        </p>
      )}
      {integrationProviders.map(({ id: provider, label }) => {
        const available = (connections.data ?? [])
          .filter(
            (connection) => connection.metadata?.integrationName === provider && connection.status?.state === "ready",
          )
          .flatMap(({ metadata }) => (metadata?.id && metadata.name ? [{ id: metadata.id, name: metadata.name }] : []));
        return (
          <IntegrationConnectionSelect
            key={provider}
            label={label}
            connections={available}
            selected={value?.[provider]?.uses}
            disabled={readOnly || connections.isPending || connections.isError}
            onChange={(name) => {
              const next = { ...value };
              if (name) next[provider] = { uses: name };
              else delete next[provider];
              onChange(Object.keys(next).length ? next : undefined);
            }}
          />
        );
      })}
    </section>
  );
}
