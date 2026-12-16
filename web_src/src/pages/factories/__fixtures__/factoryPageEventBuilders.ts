import type { FactoriesWorkOrder, FactoriesWorkOrderEvent } from "@/api-client";

import { STORYBOOK_ME_USER_ID } from "./factoryPageIds";

export const REFUND_LINE = { id: "line-plan-and-implement", name: "plan-and-implement" };

interface StepExecutionEventFixture {
  order: FactoriesWorkOrder;
  stepName: string;
  at: string;
  runId: string;
  appId: string;
  result?: "passed" | "failed";
}

interface CommentAuthorFixture {
  kind: "user" | "automation";
  userId?: string;
  automation?: {
    nodeId?: string;
    nodeName?: string;
    appId?: string;
    appName?: string;
    lineId?: string;
    lineName?: string;
    stepIndex?: number;
    stepName?: string;
  };
}

interface AutomationRefFixture {
  nodeId?: string;
  nodeName?: string;
  appId?: string;
  appName?: string;
  lineId?: string;
  lineName?: string;
  stepIndex?: number;
  stepName?: string;
}

// The lifecycle emits `order.status.updated` for every transition (creation,
// open, close). This helper wraps the common `draft → open` promotion — the
// closest analogue to the old `order.opened` event — for readable fixtures.
export function openedWorkOrderEvent(order: FactoriesWorkOrder, at: string): FactoriesWorkOrderEvent {
  return statusUpdatedEvent(order, at, {
    fromState: "draft",
    toState: "open",
    actor: { id: order.createdBy?.user?.id ?? STORYBOOK_ME_USER_ID },
  });
}

export function stepExecutionCreatedEvent(input: StepExecutionEventFixture): FactoriesWorkOrderEvent {
  const { order, stepName, at, runId, appId } = input;
  return {
    type: "step.execution.created",
    timestamp: at,
    event: {
      stepName,
      order: { id: order.id, title: order.title },
      line: REFUND_LINE,
      app: { id: appId, name: stepName },
      run: { id: runId, state: "pending" },
    },
  };
}

export function stepExecutionFinishedEvent(
  input: StepExecutionEventFixture & { result: "passed" | "failed" },
): FactoriesWorkOrderEvent {
  const { order, stepName, at, runId, appId, result } = input;
  return {
    type: "step.execution.finished",
    timestamp: at,
    event: {
      stepName,
      order: { id: order.id, title: order.title },
      line: REFUND_LINE,
      app: { id: appId, name: stepName },
      run: { id: runId, state: "finished", result },
    },
  };
}

// `actor` is intentionally NOT defaulted: canvas-driven transitions in
// production carry `automation` (+ run/app) with no `user`, and the
// timeline's attribution logic prefers a user over an automation actor.
// A silent default would spoof user attribution onto canvas events and
// hide the factory-line actor stories were meant to showcase.
export function statusUpdatedEvent(
  order: FactoriesWorkOrder,
  at: string,
  transition: {
    fromState: string;
    toState: string;
    toResult?: string;
    actor?: { id: string };
    automation?: AutomationRefFixture;
    run?: { id: string };
    app?: { id: string };
  },
): FactoriesWorkOrderEvent {
  const { fromState, toState, toResult, actor, automation, run, app } = transition;
  return {
    type: "order.status.updated",
    timestamp: at,
    event: {
      ...(actor ? { user: { id: actor.id } } : {}),
      ...(automation ? { automation } : {}),
      ...(run ? { run } : {}),
      ...(app ? { app } : {}),
      order: { id: order.id, title: order.title },
      fromState,
      toState,
      ...(toResult ? { toResult } : {}),
    },
  };
}

export function commentAddedEvent(
  order: FactoriesWorkOrder,
  at: string,
  body: string,
  author: CommentAuthorFixture,
  run?: { id: string },
): FactoriesWorkOrderEvent {
  return {
    type: "order.comment.added",
    timestamp: at,
    event: {
      order: { id: order.id, title: order.title },
      body,
      author,
      ...(run ? { run } : {}),
    },
  };
}

export function artifactAddedEvent(
  order: FactoriesWorkOrder,
  at: string,
  artifact: {
    id: string;
    type: "markdown" | "branch";
    data?: Record<string, unknown>;
  },
  actor: { id: string } | null = { id: STORYBOOK_ME_USER_ID },
  automation?: AutomationRefFixture,
): FactoriesWorkOrderEvent {
  return {
    type: "order.artifact.added",
    timestamp: at,
    event: {
      ...(actor ? { user: { id: actor.id } } : {}),
      ...(automation ? { automation } : {}),
      order: { id: order.id, title: order.title },
      artifact,
    },
  };
}

export function pullRequestAddedEvent(
  order: FactoriesWorkOrder,
  at: string,
  pullRequest: {
    id: string;
    number?: number | string;
    url?: string;
    title?: string;
    state?: string;
  },
  actor: { id: string } | null = { id: STORYBOOK_ME_USER_ID },
  automation?: AutomationRefFixture,
): FactoriesWorkOrderEvent {
  return {
    type: "order.pull_request.added",
    timestamp: at,
    event: {
      ...(actor ? { user: { id: actor.id } } : {}),
      ...(automation ? { automation } : {}),
      order: { id: order.id, title: order.title },
      pullRequest,
    },
  };
}

// A score reported by a dedicated automation (`order.check.reported`).
// `previousScore` marks a re-score, which the timeline renders as a trend
// ("82 → 65") instead of a bare number.
export function checkReportedEvent(
  order: FactoriesWorkOrder,
  at: string,
  check: {
    name: string;
    score: number;
    maxScore: number;
    format?: "fraction" | "percent" | "boolean";
    previousScore?: number;
  },
  automation: AutomationRefFixture,
  run?: { id: string },
): FactoriesWorkOrderEvent {
  return {
    type: "order.check.reported",
    timestamp: at,
    event: {
      order: { id: order.id, title: order.title },
      check,
      automation,
      ...(run ? { run } : {}),
      ...(automation.appId ? { app: { id: automation.appId } } : {}),
    },
  };
}

// Emit a canvas-attributed close as an `order.status.updated` (open → closed)
// carrying the automation ref, matching how FactoryContext records it in
// production.
export function automationClosedEvent(
  order: FactoriesWorkOrder,
  at: string,
  result: "completed" | "failed" | "rejected",
  automation: AutomationRefFixture,
): FactoriesWorkOrderEvent {
  return statusUpdatedEvent(order, at, {
    fromState: "open",
    toState: "closed",
    toResult: result,
    automation,
  });
}
