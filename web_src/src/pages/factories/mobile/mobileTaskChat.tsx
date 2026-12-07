import { TaskChatPanel } from "../pages/work-order-split-run/TaskChatPanel";
import type { ComposerCreditVerdict } from "../pages/work-order-split-run/splitRunFooter";

export function mobileTaskChat(
  organizationId: string,
  factoryId: string,
  workOrderId: string,
  canUpdate: boolean,
  creditVerdict?: ComposerCreditVerdict,
) {
  return (
    <TaskChatPanel
      organizationId={organizationId}
      factoryId={factoryId}
      workOrderId={workOrderId}
      canUpdate={canUpdate}
      creditVerdict={creditVerdict}
    />
  );
}
