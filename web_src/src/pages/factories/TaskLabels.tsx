import type { QueryStatus } from "@tanstack/react-query";
import { Check, Plus, Tag, Trash2, X } from "lucide-react";
import { useRef, useState, type ReactNode } from "react";
import type { FactoriesTaskLabel } from "@/api-client";
import { Badge } from "@/components/reui/badge";
import { Button } from "@/components/ui/button";
import { Command, CommandInput, CommandItem, CommandList } from "@/components/ui/command";
import { LoadingButton } from "@/components/ui/loading-button";
import { usePermissions } from "@/contexts/usePermissions";
import { useDeleteTaskLabel, useTaskLabels, useUpdateTaskLabels, type TaskLabelChange } from "@/hooks/useTaskLabels";
import { useTaskLabelsEnabled } from "@/hooks/useTaskLabelsEnabled";
import { getApiErrorMessage } from "@/lib/errors";
import { cn } from "@/lib/utils";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/ui/alertDialog";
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
  const { canAct, isLoading } = usePermissions();
  const canDelete = !isLoading && canAct("factories", "update");
  if (!enabled) return null;
  const names = taskLabelNames(labels);
  const canOpenPicker = canUpdate || canDelete;
  if (!canOpenPicker || !organizationId || !factoryId || !orderId) {
    return names.length ? <LabelField names={names} /> : null;
  }
  if (!canUpdate) {
    return <LabelField names={names} editor={{ organizationId, factoryId, canDelete }} />;
  }
  return (
    <SavedTaskLabels
      key={orderId}
      organizationId={organizationId}
      factoryId={factoryId}
      orderId={orderId}
      names={names}
      canDelete={canDelete}
    />
  );
}

function SavedTaskLabels({
  organizationId,
  factoryId,
  orderId,
  names,
  canDelete,
}: Workspace & { orderId: string; names: string[]; canDelete: boolean }) {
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
      editor={{ organizationId, factoryId, canDelete, change: save.mutate, failure }}
    />
  );
}

interface LabelEditor extends Workspace {
  canDelete: boolean;
  change?: (delta: TaskLabelChange) => void;
  failure?: ReactNode;
}

function LabelField({ names, editor, disabled }: { names: string[]; editor?: LabelEditor; disabled?: boolean }) {
  const change = editor?.change;
  return (
    <div
      role="group"
      aria-label="Labels"
      className="flex max-h-28 min-w-0 flex-wrap items-center gap-1.5 overflow-y-auto"
    >
      {names.map((name) => (
        <Badge key={name} variant="outline" size="xl" className="h-auto min-h-6 max-w-full">
          <span className="wrap-anywhere whitespace-normal">{name}</span>
          {change && (
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              className="-my-0.5 -mr-1 size-6 text-muted-foreground"
              aria-label={`Remove ${name}`}
              disabled={disabled}
              onClick={() => change({ remove: [name] })}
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
  const canAdd = editor.change && names.length < MAX_TASK_LABELS;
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
          {canAdd ? "Add label" : "Edit labels"}
        </Button>
      </PopoverTrigger>
      {!open && editor.failure}
      <PopoverContent
        align="start"
        aria-label="Labels"
        className="z-[70] w-72 max-w-[calc(100vw-2rem)] p-0 in-aria-hidden:invisible"
        onEscapeKeyDown={(event) => event.stopPropagation()}
      >
        <LabelOptions editor={editor} names={names} disabled={disabled} />
        {editor.failure && <div className="border-t p-2">{editor.failure}</div>}
      </PopoverContent>
    </Popover>
  );
}

interface SavedLabel {
  id: string;
  name: string;
}

function LabelOptions({ editor, names, disabled }: { editor: LabelEditor; names: string[]; disabled?: boolean }) {
  const catalog = useTaskLabels(editor.organizationId, editor.factoryId);
  const { canDelete, change } = editor;
  const [target, setTarget] = useState<SavedLabel>();
  const input = useRef<HTMLInputElement>(null);
  const [search, setSearch] = useState("");
  const { candidate, matches, atLimit, invalid, empty, canCreate } = taskLabelOptions(search, names, catalog.data);

  const toggle = (name: string) => {
    if (!change) return;
    change(names.includes(name) ? { remove: [name] } : { add: [name] });
    setSearch("");
  };

  return (
    <>
      <Command shouldFilter={false} label="Labels">
        <CommandInput
          ref={input}
          value={search}
          onValueChange={setSearch}
          placeholder={change ? "Find or create a label" : "Find a label"}
          autoFocus
        />
        <CommandList className="max-h-[min(16rem,calc(var(--radix-popover-content-available-height)-3rem))] p-1">
          <LabelCatalogStatus
            status={catalog.status}
            canChange={Boolean(change)}
            empty={empty}
            matchCount={matches.length}
            onRetry={() => void catalog.refetch()}
          />
          {matches.map(([key, { id, name }]) => {
            const checked = names.includes(name);
            const showDelete = canDelete && id;
            return (
              <div key={key} className="group/label relative flex items-center">
                <CommandItem
                  className={cn("min-w-0 flex-1 pointer-coarse:min-h-9", !change && "data-[disabled=true]:opacity-100")}
                  value={key}
                  disabled={disabled || !change || (!checked && atLimit)}
                  onSelect={() => toggle(name)}
                >
                  <span className={cn("min-w-0 flex-1 wrap-anywhere", showDelete && "pr-8 pointer-coarse:pr-10")}>
                    {name}
                  </span>
                  {checked && <Check aria-label="Applied" />}
                </CommandItem>
                {showDelete && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    className={cn(
                      "absolute text-muted-foreground opacity-0 group-hover/label:opacity-100 hover:bg-destructive/10 hover:text-destructive focus-visible:opacity-100 pointer-coarse:size-9 pointer-coarse:opacity-100 [@media(hover:none)]:opacity-100",
                      checked ? "right-7" : "right-1",
                    )}
                    aria-label={`Delete label ${name} from workspace`}
                    disabled={disabled}
                    onKeyDown={(event) => event.stopPropagation()}
                    onClick={() => setTarget({ id, name })}
                  >
                    <Trash2 aria-hidden />
                  </Button>
                )}
              </div>
            );
          })}
          {change && invalid && (
            <p role="alert" className="p-2 text-xs text-destructive">
              Use up to 64 characters without control characters.
            </p>
          )}
          {catalog.isSuccess && change && canCreate && (
            <CommandItem value={candidate} disabled={disabled} onSelect={() => toggle(candidate)}>
              <Plus />
              <span className="min-w-0 wrap-anywhere">Create “{candidate}”</span>
            </CommandItem>
          )}
          {change && atLimit && <p className="p-2 text-xs text-muted-foreground">Remove a label to add another.</p>}
        </CommandList>
      </Command>
      {canDelete && target && (
        <DeleteLabelDialog
          editor={editor}
          label={target}
          onClose={(deleted) => {
            setTarget(undefined);
            if (deleted) setSearch("");
          }}
          restoreFocus={() => input.current?.focus()}
        />
      )}
    </>
  );
}

function LabelCatalogStatus({
  status,
  canChange,
  empty,
  matchCount,
  onRetry,
}: {
  status: QueryStatus;
  canChange: boolean;
  empty: boolean;
  matchCount: number;
  onRetry: () => void;
}) {
  if (status === "pending") {
    return <p className="p-2 text-xs text-muted-foreground">Loading labels…</p>;
  }
  if (status === "error") {
    return (
      <div role="alert" className="flex items-center gap-1 p-2 text-xs">
        Could not load labels.
        <Button type="button" size="xs" variant="link" onClick={onRetry}>
          Retry
        </Button>
      </div>
    );
  }

  const showEmptyMessage = canChange ? empty : matchCount === 0;
  if (!showEmptyMessage) return null;

  return (
    <p className="p-2 text-xs text-muted-foreground">
      {canChange ? "Type a name to create the first label." : "No labels found."}
    </p>
  );
}

function DeleteLabelDialog({
  editor,
  label,
  onClose,
  restoreFocus,
}: {
  editor: Workspace;
  label: SavedLabel;
  onClose: (deleted: boolean) => void;
  restoreFocus: () => void;
}) {
  const deletion = useDeleteTaskLabel(editor.organizationId, editor.factoryId);
  const confirm = () => deletion.mutate(label.id, { onSuccess: () => onClose(true) });

  return (
    <AlertDialog
      open
      onOpenChange={(open) => {
        if (!open && !deletion.isPending) onClose(false);
      }}
    >
      <AlertDialogContent
        className="z-[80] max-w-[min(26rem,calc(100vw-2rem))]"
        onEscapeKeyDown={(event) => event.stopPropagation()}
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          restoreFocus();
        }}
      >
        <AlertDialogHeader>
          <AlertDialogTitle className="wrap-anywhere">Delete label “{label.name}”?</AlertDialogTitle>
          <AlertDialogDescription>This removes the label from all tasks in this workspace.</AlertDialogDescription>
        </AlertDialogHeader>
        {deletion.isError && (
          <p role="alert" className="text-sm text-destructive">
            {getApiErrorMessage(deletion.error, "Could not delete the label. Try again.")}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel className="h-8 rounded-md px-4" disabled={deletion.isPending}>
            Keep label
          </AlertDialogCancel>
          <LoadingButton type="button" variant="destructive" loading={deletion.isPending} onClick={confirm}>
            Delete label
          </LoadingButton>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
