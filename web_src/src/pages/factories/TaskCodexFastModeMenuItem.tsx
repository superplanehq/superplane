import { useUpdateWorkOrder, useWorkOrder } from "@/hooks/useFactoryData";
import { getApiErrorMessage } from "@/lib/errors";
import { showErrorToast } from "@/lib/toast";
import { DropdownMenuCheckboxItem, DropdownMenuSeparator } from "@/ui/dropdownMenu";
import { useFactoryTaskIdentity } from "./factoryTaskContext";

export function TaskCodexFastModeMenuItem(props: { organizationId: string; factoryId: string; orderId?: string }) {
  const identity = useFactoryTaskIdentity();
  const orderId = props.orderId ?? identity.orderId;
  if (!orderId) return null;
  return <SavedFastMode {...props} orderId={orderId} />;
}

function SavedFastMode({
  organizationId,
  factoryId,
  orderId,
}: {
  organizationId: string;
  factoryId: string;
  orderId: string;
}) {
  const order = useWorkOrder(organizationId, factoryId, orderId);
  const update = useUpdateWorkOrder(organizationId, factoryId);
  return (
    <>
      <DropdownMenuSeparator />
      <DropdownMenuCheckboxItem
        checked={order.data?.codexFastMode === true}
        disabled={!order.data || update.isPending}
        onCheckedChange={(codexFastMode) =>
          update.mutate(
            { orderId, codexFastMode },
            { onError: (error) => showErrorToast(getApiErrorMessage(error, "Could not update fast mode.")) },
          )
        }
      >
        <span>
          Fast mode
          <span className="block text-xs text-muted-foreground">Uses more of your ChatGPT subscription.</span>
        </span>
      </DropdownMenuCheckboxItem>
    </>
  );
}
