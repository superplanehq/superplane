import type { FactoriesWorkOrder, FactoriesWorkOrderRelationshipRef } from "@/api-client";
import type { FixtureResult } from "@/pages/home/__fixtures__/handlers";

type Task = FactoriesWorkOrder;

function ref({ id, number, key, title, state, result }: Task): FactoriesWorkOrderRelationshipRef {
  return { id, number, key, title, state, result };
}

// Store the parent and prerequisites on each task. Derive both reverse links
// on read so edits, task completion, and title changes appear on both ends.
export function fixtureTaskWithRelationships(orders: Task[], task: Task): Task {
  if (!task.id) return task;
  const parent = task.relationships?.parent?.id;
  const parentTask = parent ? orders.find((item) => item.id === parent) : undefined;
  const children = orders.filter((item) => item.relationships?.parent?.id === task.id);
  const blockedBy = orders.filter((item) => task.relationships?.blockedBy?.some((r) => r.id === item.id));
  const blocking = orders.filter((item) => item.relationships?.blockedBy?.some((r) => r.id === task.id));
  if (!task.relationships && !children.length && !blocking.length) return task;
  return {
    ...task,
    relationships: {
      parent: parentTask && ref(parentTask),
      children: children.map(ref),
      blockedBy: blockedBy.map(ref),
      blocking: blocking.map(ref),
    },
    relationshipSummary: {
      subtaskCount: children.length,
      completedSubtaskCount: children.filter((item) => item.result === "RESULT_COMPLETED").length,
      openBlockerCount: blockedBy.filter((item) => item.result !== "RESULT_COMPLETED").length,
    },
  };
}

function reaches(orders: Task[], start: Task, end: Task, hierarchy: boolean): boolean {
  const pending = [start.id];
  const visited = new Set<string>();
  while (pending.length) {
    const id = pending.pop();
    if (!id || visited.has(id)) continue;
    if (id === end.id) return true;
    visited.add(id);
    const links = orders.find((item) => item.id === id)?.relationships;
    if (hierarchy) pending.push(links?.parent?.id);
    else pending.push(...(links?.blockedBy ?? []).map((item) => item.id));
  }
  return false;
}

function updateParent(links: NonNullable<Task["relationships"]>, parent: Task, remove: boolean): FixtureResult | void {
  if (remove) {
    if (links.parent?.id === parent.id) delete links.parent;
    return;
  }
  if (links.parent && links.parent.id !== parent.id) {
    return { status: 400, json: { message: "Remove the current parent before adding another." } };
  }
  links.parent = ref(parent);
}

export function updateFixtureTaskRelationship(
  orders: Task[],
  task: Task,
  related: Task,
  kind: unknown,
  remove: boolean,
): FixtureResult {
  if (kind !== "parent" && kind !== "child" && kind !== "blocking" && kind !== "blocked_by") {
    return { status: 400, json: { message: "Select a task relationship." } };
  }
  const [source, target] = kind === "child" || kind === "blocking" ? [related, task] : [task, related];
  const hierarchy = kind === "child" || kind === "parent";
  if (!remove && reaches(orders, target, source, hierarchy)) {
    return { status: 400, json: { message: "This link would create a cycle." } };
  }
  const links = source.relationships ?? {};
  if (hierarchy) {
    const error = updateParent(links, target, remove);
    if (error) return error;
  } else {
    links.blockedBy = (links.blockedBy ?? []).filter((item) => item.id !== target.id);
    if (!remove) links.blockedBy.push(ref(target));
  }
  source.relationships = links;
  return { json: { relationships: fixtureTaskWithRelationships(orders, task).relationships } };
}
