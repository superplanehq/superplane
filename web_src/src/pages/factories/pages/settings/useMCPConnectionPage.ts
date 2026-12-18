import { useState } from "react";
import { useNavigate, useParams } from "react-router";

import { usePermissions } from "@/contexts/usePermissions";
import {
  useCreateFactoryAgentResource,
  useDeleteFactoryAgentResource,
  useDisconnectFactoryAgentResourceOAuth,
  useFactoryAgentResources,
  useStartFactoryAgentResourceOAuth,
  useUpdateFactoryAgentResource,
} from "@/hooks/useFactoryAgentResources";
import { useCreateSecret } from "@/hooks/useSecrets";
import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { factoryAgentPath, factoryRouteSegment } from "../../lib/factoryPagePaths";
import type { AgentResourceConnectionDraft } from "./AgentResourceConnectionDialog";
import { AGENT_RESOURCES_COPY } from "./agentResourceCopy";
import { mcpConnectionDisplayName } from "./mcpConnectionDisplay";
import {
  confirmMCPDelete,
  disconnectMCPResource,
  saveMCPConnection,
  startMCPOAuthRedirect,
  toggleMCPEnabled,
  toggleMCPTools,
} from "./useMCPPage";

function useMCPMutations(organizationId: string, factoryId: string) {
  return {
    createResource: useCreateFactoryAgentResource(organizationId, factoryId),
    updateResource: useUpdateFactoryAgentResource(organizationId, factoryId),
    deleteResource: useDeleteFactoryAgentResource(organizationId, factoryId),
    startOAuth: useStartFactoryAgentResourceOAuth(organizationId, factoryId),
    disconnectOAuth: useDisconnectFactoryAgentResourceOAuth(organizationId, factoryId),
    createSecret: useCreateSecret(organizationId, "DOMAIN_TYPE_ORGANIZATION"),
  };
}

export function useMCPConnectionPage() {
  const { resourceId = "" } = useParams<{ resourceId: string }>();
  const { organizationId, factoryId, factory } = useFactoriesLayout();
  const factoryKey = factoryRouteSegment(factory);
  const { canAct, isLoading: permissionsLoading } = usePermissions();
  const canUpdate = canAct("factories", "update") && !permissionsLoading;
  const navigate = useNavigate();
  const connections = useFactoryAgentResources(organizationId, factoryId, "KIND_MCP_SERVER");
  const resource = connections.data?.find((entry) => entry.id === resourceId);
  const mutations = useMCPMutations(organizationId, factoryId);
  const [connectionOpen, setConnectionOpen] = useState(false);
  const [pendingDelete, setPendingDelete] = useState(false);

  const listPath = factoryAgentPath(organizationId, factoryKey);

  const openEdit = () => {
    if (!resource) {
      return;
    }
    setConnectionOpen(true);
  };

  const closeEdit = () => {
    setConnectionOpen(false);
  };

  return {
    organizationId,
    factoryId,
    factory,
    canUpdate,
    listPath,
    resource,
    displayName: resource ? mcpConnectionDisplayName(resource) : AGENT_RESOURCES_COPY.unnamedResource,
    isLoading: connections.isLoading,
    connectionOpen,
    pendingDelete,
    isSaving: mutations.updateResource.isPending || mutations.createSecret.isPending,
    isDeleting: mutations.deleteResource.isPending,
    navigateToList: () => navigate(listPath),
    openEdit,
    closeEdit,
    saveConnection: (draft: AgentResourceConnectionDraft) =>
      resource ? saveMCPConnection(mutations, connections.data ?? [], resource, draft, closeEdit) : Promise.resolve(),
    startOAuthRedirect: () => {
      if (resource) {
        void startMCPOAuthRedirect(mutations, resource);
      }
    },
    disconnect: () => {
      if (resource) {
        disconnectMCPResource(mutations, resource);
      }
    },
    toggleEnabled: (enabled: boolean) => {
      if (resource) {
        toggleMCPEnabled(mutations, resource, enabled);
      }
    },
    toggleTools: (disabledTools: string[]) => {
      if (resource) {
        toggleMCPTools(mutations, resource, disabledTools);
      }
    },
    setPendingDelete,
    confirmDelete: async () => {
      if (!resource) {
        return;
      }
      try {
        await confirmMCPDelete(mutations, resource);
        navigate(listPath);
      } catch {
        // toast handled in confirmMCPDelete
      }
    },
  };
}
