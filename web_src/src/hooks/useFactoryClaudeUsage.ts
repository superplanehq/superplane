import { useQuery } from "@tanstack/react-query";

import { factoriesListFactoryClaudeUsage } from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

/** Connected Claude subscriptions of the organization, with usage and models. */
export function useFactoryClaudeUsage(organizationId: string, factoryId: string, enabled = true) {
  return useQuery({
    queryKey: ["factories", organizationId, factoryId, "claude-usage"],
    queryFn: async ({ signal }) => {
      const response = await factoriesListFactoryClaudeUsage(
        withOrganizationHeader({ organizationId, path: { factoryId }, signal }),
      );
      if (!response.data) throw new Error("Could not load connected Claude members.");
      return { members: response.data.members ?? [], availableModels: response.data.availableModels ?? [] };
    },
    enabled: enabled && Boolean(organizationId) && Boolean(factoryId),
    refetchOnWindowFocus: false,
  });
}
