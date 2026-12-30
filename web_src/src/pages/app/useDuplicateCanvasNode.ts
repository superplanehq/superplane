import { useCallback } from "react";
import { copiedNodeSettingsNotice, omitCopiedNodeSettings } from "@/lib/saved-node-values";
import { showSuccessToast } from "@/lib/toast";
import type { ConfigurationField, SuperplaneComponentsNode } from "@/api-client";
import { appendWorkflowFragment, type useTopologyMutationCommit } from "./useTopologyMutationCommit";
import { generateNodeId, generateUniqueNodeName } from "./utils";

function duplicateNodeBaseName(node: SuperplaneComponentsNode): string {
  const trimmedName = node.name?.trim();
  if (trimmedName) return trimmedName;
  if ((node.type === "TYPE_TRIGGER" || node.type === "TYPE_ACTION") && node.component) return node.component;
  return "node";
}

function offsetDuplicateNodePosition(position: SuperplaneComponentsNode["position"]) {
  const offset = 50;
  return { x: (position?.x || 0) + offset, y: (position?.y || 0) + offset };
}

export function useDuplicateCanvasNode(
  commitTopologyMutation: ReturnType<typeof useTopologyMutationCommit>,
  getNodeEditData: (nodeId: string) => { configurationFields?: ConfigurationField[] } | null,
) {
  return useCallback(
    async (nodeId: string) => {
      let notice: string | undefined;
      const updated = await commitTopologyMutation((workflow) => {
        const nodes = workflow.spec?.nodes ?? [];
        const source = nodes.find((node) => node.id === nodeId);
        if (!source) return { workflow, changed: false };

        const baseName = duplicateNodeBaseName(source);
        const name = generateUniqueNodeName(baseName, nodes.map((node) => node.name || "").filter(Boolean));
        const id = generateNodeId(baseName, name);
        const copy = omitCopiedNodeSettings(source, getNodeEditData(nodeId)?.configurationFields);
        notice = copiedNodeSettingsNotice(copy.omitted);
        return {
          workflow: appendWorkflowFragment(workflow, [
            { ...copy.node, id, name, position: offsetDuplicateNodePosition(source.position), isCollapsed: false },
          ]),
          options: { addedNodeId: id },
        };
      });
      if (updated && notice) showSuccessToast(notice);
    },
    [commitTopologyMutation, getNodeEditData],
  );
}
