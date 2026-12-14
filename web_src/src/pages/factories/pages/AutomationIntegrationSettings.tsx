import { useId, useState, type ReactNode } from "react";
import { Check, Plus, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "@/components/ui/command";
import { useConnectedIntegrations } from "@/hooks/useIntegrations";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { IntegrationIcon } from "@/ui/componentSidebar/integrationIcons";
import { Popover, PopoverContent, PopoverTrigger } from "@/ui/popover";
import { integrationProviders, type AutomationIntegrationBindings } from "../lib/customAutomationIntegrations";

type Provider = (typeof integrationProviders)[number];
type Connection = { id: string; name: string; provider: Provider };

function ConnectionPicker({
  connections,
  selected,
  label,
  disabled,
  emptyMessage = "No ready connections available.",
  children,
  onSelect,
}: {
  connections: Connection[];
  selected?: string;
  label: string;
  disabled: boolean;
  emptyMessage?: string;
  children: ReactNode;
  onSelect: (connection: Connection) => void;
}) {
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const changeOpen = (next: boolean) => {
    setOpen(next);
    if (!next) setSearch("");
  };
  const matchingConnections = connections.filter((connection) =>
    [connection.name, connection.provider.id, connection.provider.label].some((name) =>
      name.toLowerCase().includes(search.trim().toLowerCase()),
    ),
  );
  return (
    <Popover open={open && !disabled} onOpenChange={changeOpen}>
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant={selected ? "ghost" : "outline"}
          size="sm"
          className="w-fit gap-1.5"
          role="combobox"
          aria-label={label}
          aria-expanded={open && !disabled}
          aria-haspopup="listbox"
          disabled={disabled}
        >
          {children}
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="end"
        className="w-80 max-w-[calc(100vw-2rem)] p-0"
        onEscapeKeyDown={(event) => event.stopPropagation()}
      >
        <Command label="Search connections" shouldFilter={false}>
          <CommandInput
            placeholder="Search connections…"
            aria-label="Search connections"
            autoFocus
            value={search}
            onValueChange={setSearch}
          />
          <CommandList aria-label="Integration connections">
            <CommandEmpty>{connections.length ? "No matching connections." : emptyMessage}</CommandEmpty>
            <CommandGroup>
              {matchingConnections.map((connection) => (
                <CommandItem
                  key={connection.id}
                  value={connection.id}
                  className="gap-3 px-3 py-2"
                  onSelect={() => {
                    if (disabled) return;
                    onSelect(connection);
                    changeOpen(false);
                  }}
                >
                  <IntegrationIcon integrationName={connection.provider.id} className="size-4" />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate">{connection.name}</span>
                    <span className="block text-xs text-muted-foreground">{connection.provider.label}</span>
                  </span>
                  {selected === connection.name && <Check className="size-4" aria-hidden />}
                </CommandItem>
              ))}
            </CommandGroup>
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  );
}

function SelectedConnection({
  provider,
  name,
  connections,
  disabled,
  unavailable,
  onSelect,
  onRemove,
}: {
  provider: Provider;
  name: string;
  connections: Connection[];
  disabled: boolean;
  unavailable: boolean;
  onSelect: (connection: Connection) => void;
  onRemove: () => void;
}) {
  return (
    <li className="flex items-center gap-3 rounded-md border px-3 py-2.5">
      <IntegrationIcon integrationName={provider.id} className="size-5" />
      <div className="min-w-0 flex-1">
        <p className="text-sm font-medium">{provider.label}</p>
        <p className="truncate text-sm text-muted-foreground" title={name}>
          {name}
          {unavailable && " (unavailable)"}
        </p>
      </div>
      <ConnectionPicker
        connections={connections}
        selected={name}
        label={`Change ${provider.label} connection`}
        disabled={disabled}
        onSelect={onSelect}
      >
        Change
      </ConnectionPicker>
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        aria-label={`Remove ${provider.label} connection`}
        disabled={disabled}
        onClick={onRemove}
      >
        <X className="size-4" aria-hidden />
      </Button>
    </li>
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
  const query = useConnectedIntegrations(organizationId);
  const readOnly = useFactoryConfigurationReadOnly();
  const headingId = useId();
  const disabled = readOnly || query.isPending || query.isError;
  const connections = integrationProviders.flatMap((provider) =>
    (query.data ?? [])
      .filter(
        (connection) => connection.metadata?.integrationName === provider.id && connection.status?.state === "ready",
      )
      .flatMap(({ metadata }) =>
        metadata?.id && metadata.name ? [{ id: metadata.id, name: metadata.name, provider }] : [],
      ),
  );
  const selected = integrationProviders.flatMap((provider) => {
    const name = value?.[provider.id]?.uses;
    return name ? [{ provider, name }] : [];
  });
  const available = connections.filter((connection) => !value?.[connection.provider.id]);
  const update = (provider: Provider["id"], name?: string) => {
    if (disabled) return;
    const next = { ...value };
    if (name) next[provider] = { uses: name };
    else delete next[provider];
    onChange(Object.keys(next).length ? next : undefined);
  };
  const selectConnection = (connection: Connection) => update(connection.provider.id, connection.name);
  return (
    <section aria-labelledby={headingId} className="space-y-4 border-t p-6">
      <div className="space-y-2">
        <div className="flex items-center justify-between gap-3">
          <h3 id={headingId} className="font-medium">
            Integrations
          </h3>
          <ConnectionPicker
            connections={available}
            label="Add integration"
            disabled={disabled}
            emptyMessage={connections.length ? "All available integrations are selected." : undefined}
            onSelect={selectConnection}
          >
            <Plus className="size-3.5" aria-hidden />
            Add integration
          </ConnectionPicker>
        </div>
        <p className="text-sm text-muted-foreground">
          Select connections for JavaScript, Bash, and MCP. Each connection enables the actions that its permissions
          allow.
        </p>
      </div>
      {query.isPending && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading connections…
        </p>
      )}
      {query.isError && (
        <div role="alert" className="flex items-center justify-between gap-3 text-sm">
          <p className="text-destructive">SuperPlane could not load the organization connections.</p>
          <Button type="button" variant="ghost" size="sm" onClick={() => void query.refetch()}>
            Try again
          </Button>
        </div>
      )}
      {selected.length > 0 && (
        <ul aria-label="Selected integrations" className="space-y-2">
          {selected.map(({ provider, name }) => (
            <SelectedConnection
              key={provider.id}
              provider={provider}
              name={name}
              connections={connections.filter((connection) => connection.provider.id === provider.id)}
              disabled={disabled}
              unavailable={
                !query.isPending &&
                !query.isError &&
                !connections.some((connection) => connection.provider.id === provider.id && connection.name === name)
              }
              onSelect={selectConnection}
              onRemove={() => update(provider.id)}
            />
          ))}
        </ul>
      )}
    </section>
  );
}
