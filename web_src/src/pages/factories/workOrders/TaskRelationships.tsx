import type { FactoriesWorkOrder } from "@/api-client";
import { Button } from "@/components/ui/button";
import { Command, CommandEmpty, CommandInput, CommandItem, CommandList } from "@/components/ui/command";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { usePermissions } from "@/contexts/usePermissions";
import { useCreateWorkOrder, useFactoryWorkOrders, useUpdateWorkOrderRelationship } from "@/hooks/useFactoryData";
import { getApiErrorMessage } from "@/lib/errors";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/ui/collapsible";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/ui/dropdownMenu";
import { ChevronDown, ChevronRight, Link2, ListTree, Plus, Unlink } from "lucide-react";
import { useId, useState, type ReactNode, type FormEvent } from "react";
import { Link } from "react-router";
import { isCodexActionCancelled } from "../codex/codexActionContext";
import { MAX_DERIVED_WORK_ORDER_TITLE_LENGTH } from "../lib/derivedWorkOrderTitle";
import { workOrderDetailPath } from "../lib/factoryPagePaths";
import {
  getWorkOrderDisplayKey,
  getWorkOrderDisplayStatus,
  getWorkOrderDisplayStatusMeta,
} from "../lib/workOrderProgress";
import { WorkOrderStatusIcon } from "./WorkOrderStatusIcon";

type Relationship = "parent" | "child" | "blocked_by" | "blocking";
type Editor = Relationship | "create";
type RelatedTask = NonNullable<NonNullable<FactoriesWorkOrder["relationships"]>["parent"]>;

const actionLabels = {
  create: "Create subtask",
  child: "Link existing subtask",
  parent: "Add parent",
  blocked_by: "Mark as blocked by",
  blocking: "Mark as blocking",
} satisfies Record<Editor, string>;

type Props = {
  order: FactoriesWorkOrder;
  organizationId: string;
  factoryId: string;
  factoryKey: string;
};

const relationLabels = { child: "Subtasks", parent: "Parent task", blocked_by: "Blocked by", blocking: "Blocking" };
const dependencyGroups = ["parent", "blocked_by", "blocking"] as const;

function relatedTasks(order: FactoriesWorkOrder): Record<Relationship, RelatedTask[]> {
  const links = order.relationships;
  return {
    parent: links?.parent ? [links.parent] : [],
    child: links?.children ?? [],
    blocked_by: links?.blockedBy ?? [],
    blocking: links?.blocking ?? [],
  };
}

export function TaskRelationships({ order, ...scope }: Props) {
  const { canAct } = usePermissions();
  const [editor, setEditor] = useState<Editor>();
  const update = useUpdateWorkOrderRelationship(scope.organizationId, scope.factoryId, order.id ?? "");
  const links = relatedTasks(order);
  const canEdit = canAct("work_orders", "update");
  const canAdd = canEdit && order.result !== "RESULT_ARCHIVED";
  if (!order.id || (!canAdd && !Object.values(links).some((tasks) => tasks.length))) return null;

  const setLink = (task: RelatedTask, relation: Relationship, remove: boolean) => {
    if (!task.id) return;
    update.mutate(
      { relatedOrderId: task.id, relationship: relation, remove },
      { onSuccess: () => setEditor(undefined) },
    );
  };
  const openEditor = (next: Editor) => {
    update.reset();
    setEditor(next);
  };
  const list = (relation: Relationship) => (
    <RelatedTaskList
      {...scope}
      relation={relation}
      tasks={links[relation]}
      busy={update.isPending}
      onRemove={canEdit ? (task) => setLink(task, relation, true) : undefined}
    />
  );

  return (
    <section
      aria-label="Task relationships"
      className="my-3 divide-y divide-border rounded-lg border border-border bg-card text-card-foreground"
    >
      <Subtasks tasks={links.child} canAdd={canAdd} canCreate={canAct("work_orders", "create")} onChoose={openEditor}>
        {list("child")}
      </Subtasks>
      <div className="px-3">
        <div className="flex min-h-10 items-center justify-between gap-2">
          <h3 className="flex items-center gap-2 text-sm font-medium">
            <Link2 className="size-4 text-muted-foreground" aria-hidden />
            Relationships
          </h3>
          {canAdd && (
            <RelationshipMenu
              label="Add relationship"
              options={links.parent.length ? ["blocked_by", "blocking"] : ["parent", "blocked_by", "blocking"]}
              onChoose={openEditor}
            />
          )}
        </div>
        {dependencyGroups
          .filter((relation) => links[relation].length)
          .map((relation) => (
            <div key={relation} className="pb-2">
              <h4 className="text-xs font-medium text-muted-foreground">{relationLabels[relation]}</h4>
              {list(relation)}
            </div>
          ))}
      </div>
      {update.isError && !editor && <RelationshipError error={update.error} />}
      {editor && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) {
              setEditor(undefined);
              update.reset();
            }
          }}
        >
          <DialogContent aria-describedby={undefined} className="max-w-md gap-3">
            <DialogHeader>
              <DialogTitle>{actionLabels[editor]}</DialogTitle>
            </DialogHeader>
            {editor === "create" ? (
              <CreateSubtask {...scope} parentOrderId={order.id} onCreated={() => setEditor(undefined)} />
            ) : (
              <TaskPicker
                {...scope}
                excluded={new Set([order.id, ...links[editor].map((task) => task.id)])}
                onSelect={(task) => setLink(task, editor, false)}
                busy={update.isPending}
              />
            )}
            {update.isError && <RelationshipError error={update.error} />}
          </DialogContent>
        </Dialog>
      )}
    </section>
  );
}

function Subtasks({
  tasks,
  canAdd,
  canCreate,
  onChoose,
  children,
}: {
  tasks: RelatedTask[];
  canAdd: boolean;
  canCreate: boolean;
  onChoose: (editor: Editor) => void;
  children: ReactNode;
}) {
  return (
    <Collapsible defaultOpen>
      <div className="flex min-h-10 items-center justify-between gap-2 px-3">
        <CollapsibleTrigger
          disabled={!tasks.length}
          className="group flex min-w-0 items-center gap-2 rounded-sm text-sm font-medium focus-visible:outline-ring"
        >
          <ListTree className="size-4 text-muted-foreground" aria-hidden />
          Subtasks
          {tasks.length > 0 && (
            <>
              <span
                className="rounded-full bg-muted px-1.5 text-xs font-normal tabular-nums text-muted-foreground"
                title="Completed subtasks"
              >
                {tasks.filter((task) => task.result === "RESULT_COMPLETED").length} / {tasks.length}
              </span>
              <ChevronRight className="size-3 text-muted-foreground group-data-[state=open]:rotate-90" aria-hidden />
            </>
          )}
        </CollapsibleTrigger>
        {canAdd && (
          <RelationshipMenu
            label="Add subtask"
            options={canCreate ? ["create", "child"] : ["child"]}
            onChoose={onChoose}
          />
        )}
      </div>
      {tasks.length > 0 && <CollapsibleContent className="px-2 pb-2">{children}</CollapsibleContent>}
    </Collapsible>
  );
}

function RelatedTaskList({
  tasks,
  relation,
  organizationId,
  factoryKey,
  busy,
  onRemove,
}: {
  tasks: RelatedTask[];
  relation: Relationship;
  organizationId: string;
  factoryKey: string;
  busy: boolean;
  onRemove?: (task: RelatedTask) => void;
}) {
  return (
    <ul>
      {tasks.map((task) => {
        const key = getWorkOrderDisplayKey(task, factoryKey);
        return (
          <li key={task.id} className="group/related flex min-w-0 items-center gap-1 rounded-md hover:bg-muted/60">
            <RelatedTaskReference
              task={task}
              displayKey={key}
              organizationId={organizationId}
              factoryKey={factoryKey}
            />
            {onRemove && (
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={`Remove ${key} from ${relationLabels[relation]}`}
                title="Remove link"
                disabled={busy}
                className="text-muted-foreground sm:opacity-0 sm:group-hover/related:opacity-100 sm:focus-visible:opacity-100"
                onClick={() => onRemove(task)}
              >
                <Unlink className="size-3.5" />
              </Button>
            )}
          </li>
        );
      })}
    </ul>
  );
}

function RelatedTaskReference({
  task,
  displayKey,
  organizationId,
  factoryKey,
}: Pick<Props, "organizationId" | "factoryKey"> & { task: RelatedTask; displayKey: string }) {
  const status = getWorkOrderDisplayStatus(task);
  const archived = task.result === "RESULT_ARCHIVED";
  const label = (
    <>
      <WorkOrderStatusIcon
        status={status}
        title={archived ? "Archived" : getWorkOrderDisplayStatusMeta(status).label}
      />
      <span className="truncate">{task.title}</span>
      <span className="shrink-0 text-xs text-muted-foreground">{displayKey}</span>
    </>
  );
  const row = "flex min-w-0 flex-1 items-center gap-2 rounded px-1.5 py-1.5 text-sm";
  if (archived) {
    return (
      <span className={row}>
        {label}
        <span className="text-xs text-muted-foreground">Archived</span>
      </span>
    );
  }
  return (
    <Link
      to={workOrderDetailPath(organizationId, factoryKey, task.number ?? task.id ?? "")}
      state={{ peekOrder: task }}
      className={row + " hover:underline focus-visible:outline-ring"}
    >
      {label}
    </Link>
  );
}

function RelationshipError({ error }: { error: unknown }) {
  return (
    <p role="alert" className="p-2 text-sm text-destructive">
      {getApiErrorMessage(error, "Could not update the task relationship.")}
    </p>
  );
}

function RelationshipMenu({
  label,
  options,
  onChoose,
}: {
  label: string;
  options: Editor[];
  onChoose: (next: Editor) => void;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button type="button" variant="ghost" size="xs" className="gap-1 text-muted-foreground" aria-label={label}>
          <Plus className="size-3.5" /> Add <ChevronDown className="size-3" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {options.map((option) => (
          <DropdownMenuItem key={option} onSelect={() => onChoose(option)}>
            {actionLabels[option]}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function TaskPicker({
  organizationId,
  factoryId,
  factoryKey,
  excluded,
  busy,
  onSelect,
}: Omit<Props, "order"> & {
  excluded: Set<string | undefined>;
  busy: boolean;
  onSelect: (task: RelatedTask) => void;
}) {
  const tasks = useFactoryWorkOrders(organizationId, factoryId);
  const [query, setQuery] = useState("");
  const search = query.trim().replace(/^#/, "").toLowerCase();
  const choices = (tasks.data ?? [])
    .filter(
      (task) =>
        task.id &&
        !excluded.has(task.id) &&
        `${getWorkOrderDisplayKey(task, factoryKey)} ${task.title}`.toLowerCase().includes(search),
    )
    .slice(0, 50);

  return (
    <Command shouldFilter={false} className="rounded-md border">
      <CommandInput
        aria-label="Search workspace tasks"
        placeholder="Search by title or task number…"
        value={query}
        onValueChange={setQuery}
      />
      <CommandList aria-busy={busy || tasks.isLoading}>
        {tasks.isError ? (
          <div role="alert" className="p-3 text-sm">
            Could not load tasks.{" "}
            <Button variant="link" onClick={() => void tasks.refetch()}>
              Retry
            </Button>
          </div>
        ) : (
          <CommandEmpty>{tasks.isLoading ? "Loading tasks…" : "No matching tasks."}</CommandEmpty>
        )}
        {choices.map((task) => (
          <CommandItem key={task.id} value={task.id} onSelect={() => onSelect(task)} disabled={busy}>
            <span className="min-w-0 flex-1 truncate">{task.title}</span>
            <span className="shrink-0 text-xs text-muted-foreground">{getWorkOrderDisplayKey(task, factoryKey)}</span>
          </CommandItem>
        ))}
      </CommandList>
    </Command>
  );
}

function CreateSubtask({
  organizationId,
  factoryId,
  parentOrderId,
  onCreated,
}: {
  organizationId: string;
  factoryId: string;
  parentOrderId: string;
  onCreated: () => void;
}) {
  const id = useId();
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const create = useCreateWorkOrder(organizationId, factoryId);
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!title.trim() || create.isPending) return;
    create.mutate({ title: title.trim(), description: description.trim(), parentOrderId }, { onSuccess: onCreated });
  };
  return (
    <form onSubmit={submit} className="space-y-4">
      <div className="space-y-1">
        <Label htmlFor={id}>Title</Label>
        <Input
          id={id}
          autoFocus
          required
          maxLength={MAX_DERIVED_WORK_ORDER_TITLE_LENGTH}
          value={title}
          onChange={(event) => setTitle(event.target.value)}
        />
      </div>
      <div className="space-y-1">
        <Label htmlFor={id + "-description"}>Description (optional)</Label>
        <Textarea
          id={id + "-description"}
          maxLength={20000}
          rows={3}
          value={description}
          onChange={(event) => setDescription(event.target.value)}
        />
      </div>
      {create.isError && !isCodexActionCancelled(create.error) && (
        <p role="alert" className="text-sm text-destructive">
          {getApiErrorMessage(create.error, "Could not create the subtask.")}
        </p>
      )}
      <div className="flex justify-end">
        <Button type="submit" disabled={!title.trim() || create.isPending}>
          {create.isPending ? "Creating…" : "Create subtask"}
        </Button>
      </div>
    </form>
  );
}
