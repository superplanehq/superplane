import type {
  CanvasesCanvas,
  OrganizationsIntegration,
  SuperplaneComponentsNode as ComponentsNode,
} from "@/api-client";
import type { CustomFieldRenderer } from "../mappers/types";
import { buildNodeInfo } from "../utils";

export function renderCanvasNodeCustomField({
  renderer,
  node,
  configuration,
  context,
  liveCanvas,
}: {
  renderer: CustomFieldRenderer;
  node: ComponentsNode;
  configuration?: Record<string, unknown>;
  liveCanvas?: CanvasesCanvas | null;
  context?: {
    integration?: OrganizationsIntegration;
  };
}) {
  const liveNode =
    node.component === "incident.onIncident"
      ? liveCanvas?.spec?.nodes?.find((candidate) => candidate.id === node.id && candidate.component === node.component)
      : undefined;
  const nodeWithConfiguration = {
    ...node,
    metadata: liveNode
      ? { ...node.metadata, signingSecretConfigured: liveNode.metadata?.signingSecretConfigured }
      : node.metadata,
    configuration: configuration ?? node.configuration,
  };

  return renderer.render(
    buildNodeInfo(nodeWithConfiguration),
    context && Object.keys(context).length > 0 ? context : undefined,
  );
}
