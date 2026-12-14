import { useState } from "react";
import type { CanvasesCanvas, FactoriesFactory, FactoriesFactoryOnboarding } from "@/api-client";
import { useFactory } from "./useFactoryData";
import { useCanvas } from "./useCanvasData";
import { useFactoryLineRunnerModels } from "./useFactoryLineRunnerModels";
import { configuredWorkspaceSubscription } from "@/lib/subscriptionAssignment";
import type { SplitRunFixture } from "@/pages/factories/pages/work-order-split-run/splitRunMocks";
import { primaryAgentNode } from "@/pages/factories/lib/columnCanvasAgent";
import { IMPLEMENT_AGENT_NODE_ID } from "@/pages/factories/lib/columnAutomationHeadline";
import {
  draftStartSupportsFastMode,
  type DraftStartSelection,
} from "@/pages/factories/pages/work-order-split-run/draftStartModel";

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

function savedAgentDefaults(canvas?: CanvasesCanvas): DraftStartSelection | undefined {
  if (!canvas) return undefined;
  const configuration = primaryAgentNode(canvas.spec, IMPLEMENT_AGENT_NODE_ID)?.configuration;
  return {
    model: typeof configuration?.model === "string" ? configuration.model : "auto",
    thinkingLevel: typeof configuration?.thinkingLevel === "string" ? configuration.thinkingLevel : "",
  };
}

export function draftStartDefaultsStatus(defaults: DraftStartDefaults): string {
  return defaults.isError ? "Implementation defaults unavailable" : "Loading Implementation defaults";
}

export type DraftStartDefaults = ReturnType<typeof useDraftStartDefaults>;

export function useDraftStartSelection(identity: string) {
  const [state, setState] = useState<{ identity: string; selection: DraftStartSelection }>({ identity, selection: {} });
  if (state.identity !== identity) {
    setState({ identity, selection: {} });
  }
  return {
    selection: state.identity === identity ? state.selection : {},
    onChange: (selection: DraftStartSelection) => setState({ identity, selection }),
  };
}

type DraftStartControlsArgs = {
  organizationId?: string;
  factoryId?: string;
  orderId?: string;
  lineId?: string;
  lineName?: string;
  fixture: SplitRunFixture;
  planningEnabled: boolean;
  onboarding?: FactoriesFactoryOnboarding;
  canUpdate: boolean;
};

export function useDraftStartControls({
  organizationId,
  factoryId,
  orderId,
  lineId,
  lineName,
  fixture,
  planningEnabled,
  onboarding,
  canUpdate,
}: DraftStartControlsArgs) {
  const defaults = useDraftStartDefaults(organizationId, factoryId, lineName, lineId);
  const { selection, onChange } = useDraftStartSelection(`${factoryId}:${orderId}:${lineId ?? lineName}`);
  const hasStart = fixture.footer.kind === "draft" && fixture.footer.actions.some((action) => action.kind === "start");
  const usesCodexSubscription = configuredWorkspaceSubscription(onboarding) === "codex";
  const { data: catalog } = useFactoryLineRunnerModels(
    organizationId,
    factoryId,
    lineName,
    hasStart && (planningEnabled || usesCodexSubscription),
    fixture.assigneeIds?.length ? orderId : undefined,
  );
  const task =
    usesCodexSubscription && canUpdate && organizationId && factoryId && orderId
      ? { organizationId, factoryId, orderId }
      : undefined;
  const supportsFastMode = draftStartSupportsFastMode(defaults.values?.model, catalog);
  const fastModeTask = hasStart && supportsFastMode ? task : undefined;
  return { selection, onChange, defaults, hasStart, catalog, task, fastModeTask };
}
