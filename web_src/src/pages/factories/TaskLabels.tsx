import { Check, Plus, Tag, X } from "lucide-react";
import { useState, type ReactNode } from "react";
import type { FactoriesTaskLabel } from "@/api-client";
import { Badge } from "@/components/reui/badge";
import { Button } from "@/components/ui/button";
import { Command, CommandInput, CommandItem, CommandList } from "@/components/ui/command";
import { useTaskLabels, useUpdateTaskLabels, type TaskLabelChange } from "@/hooks/useTaskLabels";
import { useTaskLabelsEnabled } from "@/hooks/useTaskLabelsEnabled";
import { getApiErrorMessage } from "@/lib/errors";
import { Popover, PopoverContent, PopoverTrigger } from "@/ui/popover";
import { MAX_TASK_LABELS, taskLabelNames, taskLabelOptions } from "./lib/taskLabels";

interface Workspace {
  organizationId: string;
  factoryId: string;
}

interface TaskLabelsProps extends Partial<Workspace> {
  orderId?: string;
  labels?: FactoriesTaskLabel[];
  canUpdate?: boolean;
}

export function TaskLabels({ organizationId, factoryId, orderId, labels, canUpdate }: TaskLabelsProps) {
  const enabled = useTaskLabelsEnabled(organizationId);
  if (!enabled) return null;
  const names = taskLabelNames(labels);
  if (!canUpdate || !organizationId || !factoryId || !orderId) {
    return names.length ? <LabelField names={names} /> : null;
  }
  return (
    <SavedTaskLabels
      key={orderId}
      organizationId={organizationId}
      factoryId={factoryId}
      orderId={orderId}
      names={names}
    />
  );
}

function SavedTaskLabels({
  organizationId,
  factoryId,
  orderId,
  names,
}: Workspace & { orderId: string; names: string[] }) {
  const save = useUpdateTaskLabels(organizationId, factoryId, orderId);
  const failure = save.isError && (
    <div role="alert" className="flex basis-full items-center gap-2 text-xs text-destructive">
      {getApiErrorMessage(save.error, "Could not save labels.")}
      <Button type="button" variant="link" size="xs" onClick={() => save.mutate(save.variables)}>
        Retry
      </Button>
    </div>
  );
  return (
    <LabelField
      names={names}
      disabled={save.isPending}
      editor={{ organizationId, factoryId, change: save.mutate, failure }}
    />
  );
}

interface LabelEditor extends Workspace {
  change: (delta: TaskLabelChange) => void;
  failure?: ReactNode;
}

function LabelField({ names, editor, disabled }: { names: string[]; editor?: LabelEditor; disabled?: boolean }) {
  return (
    <div
      role="group"
      aria-label="Labels"
      className="flex max-h-28 min-w-0 flex-wrap items-center gap-1.5 overflow-y-auto"
    >
      {names.map((name) => (
        <Badge key={name} variant="outline" size="xl" className="h-auto min-h-6 max-w-full">
          <span className="wrap-anywhere whitespace-normal">{name}</span>
          {editor && (
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              className="-my-0.5 -mr-1 size-6 text-muted-foreground"
              aria-label={`Remove ${name}`}
              disabled={disabled}
              onClick={() => editor.change({ remove: [name] })}
            >
              <X className="size-3" />
            </Button>
          )}
        </Badge>
      ))}
      {editor && <LabelPicker names={names} editor={editor} disabled={disabled} />}
    </div>
  );
}

function LabelPicker({ names, editor, disabled }: { names: string[]; editor: LabelEditor; disabled?: boolean }) {
  const [open, setOpen] = useState(false);
  const atLimit = names.length >= MAX_TASK_LABELS;
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="xs"
          className="gap-1.5 rounded-md px-1.5 text-muted-foreground"
          disabled={disabled}
        >
          <Tag className="size-3.5" />
          {atLimit ? "Edit labels" : "Add label"}
        </Button>
      </PopoverTrigger>
      {!open && editor.failure}
      <PopoverContent
        align="start"
        aria-label="Labels"
        className="z-[70] w-72 max-w-[calc(100vw-2rem)] p-0"
        onEscapeKeyDown={(event) => event.stopPropagation()}
      >
        <LabelOptions editor={editor} names={names} disabled={disabled} />
        {editor.failure && <div className="border-t p-2">{editor.failure}</div>}
      </PopoverContent>
    </Popover>
  );
}

function LabelOptions({ editor, names, disabled }: { editor: LabelEditor; names: string[]; disabled?: boolean }) {
  const catalog = useTaskLabels(editor.organizationId, editor.factoryId);
  const [search, setSearch] = useState("");
  const { candidate, matches, atLimit, invalid, empty, canCreate } = taskLabelOptions(search, names, catalog.data);

  const toggle = (name: string) => {
    editor.change(names.includes(name) ? { remove: [name] } : { add: [name] });
    setSearch("");
  };

  return (
    <Command shouldFilter={false} label="Labels">
      <CommandInput value={search} onValueChange={setSearch} placeholder="Find or create a label" autoFocus />
      <CommandList className="max-h-[min(16rem,calc(var(--radix-popover-content-available-height)-3rem))] p-1">
        {catalog.isPending && <p className="p-2 text-xs text-muted-foreground">Loading labels…</p>}
        {catalog.isError && (
          <div role="alert" className="flex items-center gap-1 p-2 text-xs">
            Could not load labels.
            <Button type="button" size="xs" variant="link" onClick={() => void catalog.refetch()}>
              Retry
            </Button>
          </div>
        )}
        {catalog.isSuccess && empty && (
          <p className="p-2 text-xs text-muted-foreground">Type a name to create the first label.</p>
        )}
        {matches.map(([key, name]) => {
          const checked = names.includes(name);
          return (
            <CommandItem
              key={key}
              value={key}
              disabled={disabled || (!checked && atLimit)}
              onSelect={() => toggle(name)}
            >
              <span className="min-w-0 flex-1 wrap-anywhere">{name}</span>
              {checked && <Check aria-label="Applied" />}
            </CommandItem>
          );
        })}
        {invalid && (
          <p role="alert" className="p-2 text-xs text-destructive">
            Use up to 64 characters without control characters.
          </p>
        )}
        {catalog.isSuccess && canCreate && (
          <CommandItem value={candidate} disabled={disabled} onSelect={() => toggle(candidate)}>
            <Plus />
            <span className="min-w-0 wrap-anywhere">Create “{candidate}”</span>
          </CommandItem>
        )}
        {atLimit && <p className="p-2 text-xs text-muted-foreground">Remove a label to add another.</p>}
      </CommandList>
    </Command>
  );
}
