import { FactoryConfigurationNotice } from "@/pages/factories/components/FactoryConfigurationNotice";
import { useFactory } from "./useFactoryData";
import { useFactoryConfigurationPolicy } from "./useFactoryConfigurationPolicy";
import { useWorkspaceConfigurationStatus } from "./useWorkspaceConfigurationStatus";

export function useCanvasConfigurationPolicy(organizationId: string | undefined, factoryId: string | undefined) {
  const workspace = useFactory(organizationId ?? "", factoryId ?? "");
  const source = useWorkspaceConfigurationStatus(organizationId ?? "", factoryId ?? "", workspace.data);
  const factory = workspace.data ? { ...workspace.data, configurationSource: source } : null;
  const policy = useFactoryConfigurationPolicy(factory, organizationId);

  return {
    configurationLocked: Boolean(factoryId) && (!factory || workspace.isError || policy.isManaged),
    configurationNotice: <FactoryConfigurationNotice factory={factory} organizationId={organizationId} />,
    readOnlyReason: policy.isManaged ? policy.reason : undefined,
  };
}
