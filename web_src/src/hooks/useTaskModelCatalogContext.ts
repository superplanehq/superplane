import { usePermissions } from "@/contexts/usePermissions";
import { useWorkOrder } from "./useFactoryData";

export type TaskModelCatalogContext = { orderId?: string; ownerId?: string; memberId?: string };

export function useTaskModelCatalogContext(
  organizationId = "",
  factoryId = "",
  orderId = "",
  initialOwnerIds?: string[],
): TaskModelCatalogContext {
  const { currentUserId } = usePermissions();
  const order = useWorkOrder(orderId ? organizationId : "", factoryId, orderId);
  const ownerIds = order.data ? (order.data.assignees ?? []).map((owner) => owner.id) : initialOwnerIds;
  return { orderId, ownerId: orderId ? ownerIds?.join(",") : undefined, memberId: currentUserId };
}
