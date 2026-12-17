import { useState } from "react";
import type { CanvasesCanvas, FactoriesFactory } from "@/api-client";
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

export function useDraftStartDefaults(
  organizationId?: string,
  factoryId?: string,
  lineName?: string,
  lineId?: string,
  cursor = false,
) {
  const factory = useFactory(organizationId ?? "", factoryId ?? "");
  const appId = implementationAppId(factory.data, lineName, lineId);
  const canvas = useCanvas(organizationId ?? "", appId ?? "");
  return {
    values: savedAgentDefaults(canvas.data, cursor),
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

function savedAgentDefaults(canvas: CanvasesCanvas | undefined, cursor: boolean): DraftStartSelection | undefined {
  if (!canvas) return undefined;
  const agent = primaryAgentNode(canvas.spec, IMPLEMENT_AGENT_NODE_ID);
  const configuration = agent?.configuration ?? {};
  if (agent?.component === "runnerCursor") {
    const requested = configuration.requestedModel ?? configuration.model;
    if (typeof requested !== "string" || !requested) return { model: "" };
    return {
      model: requested,
      cursorVariant: typeof configuration.cursorVariant === "string" ? configuration.cursorVariant : undefined,
    };
  }
  // The line can run Grok Build in another stage. Use its catalog default.
  if (cursor) return { model: "" };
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
  ownerIds?: string[];
  planningEnabled: boolean;
  footer: SplitRunFooter;
}) {
  const cursor = configuredWorkspaceSubscription(factory?.onboarding) === "cursor";
  const block = useSubscriptionAccessBlock(cursor ? "cursor" : undefined);
  const { selection, onChange } = useDraftStartSelection(`${factoryId}:${orderId}:${lineId || lineName}:${cursor}`);
  const defaults = useDraftStartDefaults(organizationId, factoryId, lineName, lineId, cursor);
  const hasStart = hasDraftStart(footer);
  const loadCatalog = hasStart && (planningEnabled || cursor);
  const query = useFactoryLineRunnerModels(
    organizationId,
    factoryId,
    lineName,
    loadCatalog,
    ownerIds?.length ? orderId : undefined,
  );
  const catalog = query.data;
  const showPicker = canShowPicker(loadCatalog, cursor, catalog?.catalogStatus, Boolean(block));
  const { currentUserId } = usePermissions();
  const issue =
    cursor && hasStart
      ? cursorStartIssue(query, isOtherOwner(ownerIds, currentUserId), selection, block?.message)
      : undefined;
  return {
    footer: withStartIssue(footer, issue),
    showPicker,
    selection: showPicker ? selection : {},
    onChange,
    defaults,
    catalog,
    startThinking: showPicker ? effectiveDraftStartThinking(selection, savedThinking(defaults), catalog) : undefined,
  };
}

function canShowPicker(loadCatalog: boolean, cursor: boolean, status: string | undefined, blocked: boolean) {
  return loadCatalog && (!cursor || (Boolean(status) && !blocked));
}

function hasDraftStart(footer: SplitRunFooter) {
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

function cursorStartIssue(
  query: { data?: FactoryLineRunnerModels; isError: boolean },
  otherOwner: boolean,
  selection: DraftStartSelection,
  accessIssue?: string,
) {
  if (query.isError) return "SuperPlane could not load Grok Build models. Reopen the task to try again.";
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
