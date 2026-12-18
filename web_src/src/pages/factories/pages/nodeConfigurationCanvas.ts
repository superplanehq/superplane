import type { CanvasesCanvas, ComponentsConcurrencySpec, ComponentsIntegrationRef } from "@/api-client";
import { materializeCanvasSpec } from "@/pages/app/lib/workflow-spec-files";
import { isAgentHarnessComponent } from "@/lib/agentRunnerSteps";
import { updateRequestedAutomationModel } from "../lib/customAutomationHostedModels";

export type NodeConfigurationUpdate = {
  nodeId: string;
  name: string;
  configuration: Record<string, unknown>;
  integration?: ComponentsIntegrationRef;
  concurrency?: ComponentsConcurrencySpec;
};

export function canvasHasNode(canvas: CanvasesCanvas, nodeId: string): boolean {
  return (canvas.spec?.nodes ?? []).some((node) => node.id === nodeId);
}

export type NodeConfigurationSave = NodeConfigurationUpdate | NodeConfigurationUpdate[];

export function applyNodeConfiguration(canvas: CanvasesCanvas, update: NodeConfigurationUpdate): CanvasesCanvas {
  const nodes = (canvas.spec?.nodes ?? []).map((node) => {
    if (node.id !== update.nodeId) {
      return node;
    }
    if (node.type === "TYPE_WIDGET") {
      return {
        ...node,
        name: update.name,
        configuration: { ...node.configuration, ...update.configuration },
      };
    }
    return {
      ...node,
      name: update.name,
      configuration: isAgentHarnessComponent(node.component)
        ? updateRequestedAutomationModel(node.configuration, update.configuration, canvas, node.component)
        : update.configuration,
      integration: update.integration,
      concurrency: update.concurrency,
    };
  });
  return {
    ...canvas,
    spec: { ...canvas.spec, nodes },
  };
}

export function applyNodeConfigurations(canvas: CanvasesCanvas, updates: NodeConfigurationUpdate[]): CanvasesCanvas {
  return updates.reduce(applyNodeConfiguration, canvas);
}

export function serializeNodeConfigurations(canvas: CanvasesCanvas, updates: NodeConfigurationUpdate[]): string {
  return materializeCanvasSpec(applyNodeConfigurations(canvas, updates));
}

export function serializeNodeConfiguration(canvas: CanvasesCanvas, update: NodeConfigurationUpdate): string {
  return serializeNodeConfigurations(canvas, [update]);
}
