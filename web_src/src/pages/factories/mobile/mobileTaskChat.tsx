import { TaskChatPanel } from "../pages/work-order-split-run/TaskChatPanel";
import type { ComposerCreditVerdict } from "../pages/work-order-split-run/splitRunFooter";

export function mobileTaskChat(
  organizationId: string,
  factoryId: string,
  workOrderId: string,
  canUpdate: boolean,
  options?: { creditVerdict?: ComposerCreditVerdict; factoryKey?: string },
) {
  return (
    <TaskChatPanel
      organizationId={organizationId}
      factoryId={factoryId}
      factoryKey={options?.factoryKey}
      workOrderId={workOrderId}
      canUpdate={canUpdate}
      creditVerdict={options?.creditVerdict}
    />
  );
}
