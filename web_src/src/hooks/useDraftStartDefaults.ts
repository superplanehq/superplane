import { useState } from "react";
import type { CanvasesCanvas, FactoriesFactory, FactoriesPendingHandOff } from "@/api-client";
import { usePermissions } from "@/contexts/usePermissions";
import { cursorCatalogMessage, cursorVariantSelection } from "@/lib/selectableLLMModels";
import { configuredWorkspaceSubscription } from "@/lib/subscriptionAssignment";
import { useSubscriptionAccessBlock } from "@/pages/factories/subscriptions/subscriptionActionContext";
import { useFactoryLineRunnerModels, type FactoryLineRunnerModels } from "./useFactoryLineRunnerModels";
import { useFactory } from "./useFactoryData";
import { useCanvas } from "./useCanvasData";
import { primaryAgentNode } from "@/pages/factories/lib/columnCanvasAgent";
import { IMPLEMENT_AGENT_NODE_ID } from "@/pages/factories/lib/columnAutomationHeadline";
import {
  effectiveDraftStartThinking,
  type DraftStartSelection,
} from "@/pages/factories/pages/work-order-split-run/draftStartModel";
import type { SplitRunFooter } from "@/pages/factories/pages/work-order-split-run/splitRunFooter";

export function useDraftStartDefaults(organizationId?: string, factoryId?: string, lineName?: string, lineId?: string) {
  const factory = useFactory(organizationId ?? "", factoryId ?? "");
  const appId = implementationAppId(factory.data, lineName, lineId);
  const canvas = useCanvas(organizationId ?? "", appId ?? "");
  return {
    values: savedAgentDefaults(canvas.data),
    isLoading: factory.isPending || Boolean(appId && canvas.isPending),
    isError: factory.isError || canvas.isError || Boolean(factory.data && !appId),
    retry: () => {
      void factory.refetch();
      void canvas.refetch();
    },
  };
}

function implementationAppId(factory: FactoriesFactory | undefined, lineName?: string, lineId?: string) {
  const line = factory?.lines?.find((item) => (lineId ? item.id === lineId : item.name === lineName));
  const steps = line?.steps ?? [];
  return (
    steps.find((step) => step.app?.entrypoint === "start-implementation")?.app?.app ??
    steps.find((step) => step.app?.app)?.app?.app
  );
}

function savedAgentDefaults(canvas: CanvasesCanvas | undefined): DraftStartSelection | undefined {
  if (!canvas) return undefined;
  const agent = primaryAgentNode(canvas.spec, IMPLEMENT_AGENT_NODE_ID);
  const configuration = agent?.configuration ?? {};
  // The line catalog provides the default for Grok Build stages.
  if (agent?.component === "runnerCursor") return { model: "" };
  return {
    model: typeof configuration.model === "string" ? configuration.model : "auto",
    thinkingLevel: typeof configuration.thinkingLevel === "string" ? configuration.thinkingLevel : "",
  };
}

export function draftStartDefaultsStatus(defaults: DraftStartDefaults): string {
  return defaults.isError ? "Implementation defaults unavailable" : "Loading Implementation defaults";
}

export type DraftStartDefaults = ReturnType<typeof useDraftStartDefaults>;

function useDraftStartSelection(identity: string) {
  const [state, setState] = useState<{ identity: string; selection: DraftStartSelection }>({ identity, selection: {} });
  if (state.identity !== identity) {
    setState({ identity, selection: {} });
  }
  return {
    selection: state.identity === identity ? state.selection : {},
    onChange: (selection: DraftStartSelection) => setState({ identity, selection }),
  };
}

export function useDraftStartModels({
  organizationId,
  factoryId,
  factory,
  orderId,
  lineName,
  lineId,
  pendingHandoff,
  ownerIds,
  planningEnabled,
  footer,
}: {
  organizationId?: string;
  factoryId?: string;
  factory?: FactoriesFactory;
  orderId?: string;
  lineName?: string;
  lineId?: string;
  pendingHandoff?: FactoriesPendingHandOff;
  ownerIds?: string[];
  planningEnabled: boolean;
  footer: SplitRunFooter;
}) {
  const cursor = configuredWorkspaceSubscription(factory?.onboarding) === "cursor";
  const block = useSubscriptionAccessBlock(cursor ? "cursor" : undefined);
  const { currentUserId } = usePermissions();
  const startLine = resolveDraftStartLine(factory, { id: lineId, name: lineName }, pendingHandoff);
  const identity = JSON.stringify([
    organizationId,
    factoryId,
    orderId,
    startLine.id ?? startLine.name,
    cursor,
    currentUserId,
    ownerIds,
  ]);
  const { selection, onChange } = useDraftStartSelection(identity);
  const defaults = useDraftStartDefaults(organizationId, factoryId, startLine.name, startLine.id);
  // Verify records a passed stage without running a model or spending credits.
  const verifyHandoff = pendingHandoff?.column === "verify";
  const loadCatalog = needsStartCatalog(footer, startLine, verifyHandoff, planningEnabled || cursor);
  const checkCursorCatalog = cursor && loadCatalog;
  const assignedOrderId = ownerIds?.length ? orderId : undefined;
  const query = useFactoryLineRunnerModels(organizationId, factoryId, startLine.name, loadCatalog, {
    orderId: assignedOrderId,
    initialOwnerIds: ownerIds,
  });
  const catalog = query.data;
  const showPicker = loadCatalog && canShowPicker(cursor, planningEnabled, catalog, Boolean(block));
  const issue = draftStartIssue(query, selection, {
    lineIssue: startLine.issue,
    checkCursorCatalog,
    otherOwner: isOtherOwner(ownerIds, currentUserId),
    accessIssue: block?.message,
  });
  return {
    footer: withStartIssue(footer, issue),
    startLineName: startLine.name,
    showPicker,
    selection: showPicker ? selection : {},
    onChange,
    defaults,
    catalog,
    startFunding: draftStartFunding(verifyHandoff, checkCursorCatalog, catalog),
    startThinking: showPicker ? effectiveDraftStartThinking(selection, savedThinking(defaults), catalog) : undefined,
  };
}

type DraftStartLine = { id?: string; name?: string; issue?: string };

function resolveDraftStartLine(
  factory: FactoriesFactory | undefined,
  boardLine: DraftStartLine,
  pendingHandoff?: FactoriesPendingHandOff,
): DraftStartLine {
  // ResumeHandOffWorkOrder dispatches implementation on the line saved with the handoff.
  if (pendingHandoff?.column !== "implement") return boardLine;
  const id = pendingHandoff.lineId;
  const name = id ? factory?.lines?.find((line) => line.id === id)?.name : undefined;
  const issue = factory && !name ? "The workflow line for this handoff is unavailable." : undefined;
  return { id, name, issue };
}

function draftStartFunding(verifyHandoff: boolean, useOwnerCatalog: boolean, catalog?: FactoryLineRunnerModels) {
  if (verifyHandoff) return { usesHostedFunding: false };
  // While the owner's catalog loads, do not fall back to the caller's funding.
  if (useOwnerCatalog) return { usesHostedFunding: catalog?.usesHostedFunding };
  return undefined;
}

function canShowPicker(
  cursor: boolean,
  planningEnabled: boolean,
  catalog: FactoryLineRunnerModels | undefined,
  blocked: boolean,
) {
  if (catalog?.catalogStatus) return !blocked;
  return planningEnabled && (!cursor || Boolean(catalog));
}

function needsStartCatalog(
  footer: SplitRunFooter,
  line: DraftStartLine,
  verifyHandoff: boolean,
  pickerEnabled: boolean,
) {
  if (!pickerEnabled || verifyHandoff || line.issue) return false;
  return footer.kind === "draft" && footer.actions.some((action) => action.kind === "start");
}

function savedThinking(defaults: DraftStartDefaults) {
  return defaults.values?.thinkingLevel;
}

function isOtherOwner(ownerIds?: string[], currentUserId?: string) {
  return Boolean(currentUserId && ownerIds?.[0] && ownerIds[0] !== currentUserId);
}

function withStartIssue(footer: SplitRunFooter, issue?: string) {
  if (!issue) return footer;
  return {
    ...footer,
    actions: footer.actions.map((action) => (action.kind === "start" ? { ...action, modelIssue: issue } : action)),
  };
}

function draftStartIssue(
  query: { data?: FactoryLineRunnerModels; isLoadingError: boolean },
  selection: DraftStartSelection,
  {
    lineIssue,
    checkCursorCatalog,
    otherOwner,
    accessIssue,
  }: { lineIssue?: string; checkCursorCatalog: boolean; otherOwner: boolean; accessIssue?: string },
) {
  if (lineIssue || !checkCursorCatalog) return lineIssue;
  if (query.isLoadingError) return "SuperPlane could not load Grok Build models. Reopen the task to try again.";
  const catalog = query.data;
  if (!catalog) return "Loading Grok Build models…";
  if (!catalog.catalogStatus) return undefined;
  if (accessIssue) return accessIssue;
  if (catalog.catalogStatus !== "ready" || !catalog.models.length)
    return cursorCatalogMessage(catalog.catalogStatus, otherOwner);
  return cursorSelectionIssue(catalog, selection);
}

function cursorSelectionIssue(catalog: FactoryLineRunnerModels, selection: DraftStartSelection) {
  // The server resolves inherited settings separately for each stage.
  if (!selection.model) return undefined;
  const chosen = catalog.models.find((entry) => entry.id === selection.model);
  if (!chosen) return "This Grok Build model is unavailable. Select another model for this run.";
  if (cursorVariantSelection(chosen.cursorVariants, selection.cursorVariant).unavailable) {
    return "This Grok Build variant is unavailable. Select a model or variant for this run.";
  }
  return undefined;
}
