import { useTaskModelCatalogContext, type TaskModelCatalogContext } from "./useTaskModelCatalogContext";
import { useQuery } from "@tanstack/react-query";

import { organizationsListSelectableLlmModels } from "@/api-client";
import {
  selectableLLMModelsFromResponse,
  type SelectableLLMModel,
  type SelectableLLMSourceID,
} from "@/lib/selectableLLMModels";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

export function selectableLLMModelsQueryKey(
  organizationId: string,
  factoryId?: string,
  sources?: string,
  context: TaskModelCatalogContext = {},
  harness = "",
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
    harness,
  ] as const;
}

export function useSelectableLLMModels(
  organizationId: string | undefined,
  options?: {
    factoryId?: string;
    sources?: SelectableLLMSourceID[];
    orderId?: string;
    harness?: string;
    enabled?: boolean;
  },
) {
  const orderId = options?.orderId;
  const context = useTaskModelCatalogContext(organizationId, options?.factoryId, orderId);
  const factoryId = options?.factoryId;
  const sources = options?.sources;
  const harness = options?.harness;
  const enabled = options?.enabled ?? true;
  return useQuery({
    queryKey: selectableLLMModelsQueryKey(organizationId ?? "", factoryId, sources?.join(",") ?? "", context, harness),
    queryFn: async (): Promise<SelectableLLMModel[]> => {
      const response = await organizationsListSelectableLlmModels(
        withOrganizationHeader({
          organizationId: organizationId!,
          path: { id: organizationId! },
          query: { factoryId, ...(orderId ? { orderId } : {}), ...(harness ? { harness } : {}) },
        }),
      );
      return selectableLLMModelsFromResponse(response.data?.models ?? [], sources);
    },
    enabled: Boolean(organizationId && enabled),
    staleTime: 30 * 1000,
  });
}
