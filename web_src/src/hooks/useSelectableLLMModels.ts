import { useTaskModelCatalogContext, type TaskModelCatalogContext } from "./useTaskModelCatalogContext";
import { useQuery } from "@tanstack/react-query";

import { organizationsListSelectableLlmModels } from "@/api-client";
import {
  selectableLLMModelsFromResponse,
  selectableThinkingLevels,
  type SelectableLLMSourceID,
} from "@/lib/selectableLLMModels";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

export function selectableLLMModelsQueryKey(
  organizationId: string,
  factoryId?: string,
  sources?: string,
  context: TaskModelCatalogContext = {},
) {
  return [
    "organizations",
    organizationId,
    "selectable-llm-models",
    factoryId ?? "",
    sources ?? "",
    context.orderId ?? "",
    context.ownerId ?? "",
    context.memberId ?? "",
  ] as const;
}

export function useSelectableLLMModels(
  organizationId: string | undefined,
  options?: { factoryId?: string; sources?: SelectableLLMSourceID[]; orderId?: string; enabled?: boolean },
) {
  const orderId = options?.orderId;
  const context = useTaskModelCatalogContext(organizationId, options?.factoryId, orderId);
  const factoryId = options?.factoryId;
  const sources = options?.sources;
  const enabled = options?.enabled ?? true;
  const query = useQuery({
    queryKey: selectableLLMModelsQueryKey(organizationId ?? "", factoryId, sources?.join(",") ?? "", context),
    queryFn: async () => {
      const response = await organizationsListSelectableLlmModels(
        withOrganizationHeader({
          organizationId: organizationId!,
          path: { id: organizationId! },
          query: { factoryId, ...(orderId ? { orderId } : {}) },
        }),
      );
      return {
        models: selectableLLMModelsFromResponse(response.data?.models ?? [], sources),
        defaultThinkingLevels: selectableThinkingLevels(response.data?.defaultThinking),
      };
    },
    enabled: Boolean(organizationId && enabled),
    staleTime: 30 * 1000,
  });
  return { ...query, data: query.data?.models, defaultThinkingLevels: query.data?.defaultThinkingLevels };
}
