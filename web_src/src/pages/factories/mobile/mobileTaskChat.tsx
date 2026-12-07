import { TaskChatPanel } from "../pages/work-order-split-run/TaskChatPanel";

export function mobileTaskChat(organizationId: string, factoryId: string, workOrderId: string, canUpdate: boolean) {
  return (
    <TaskChatPanel
      organizationId={organizationId}
      factoryId={factoryId}
      workOrderId={workOrderId}
      canUpdate={canUpdate}
    />
  );
}
