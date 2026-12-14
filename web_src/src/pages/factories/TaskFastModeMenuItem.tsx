import { ChevronDown } from "lucide-react";
import { Button } from "@/components/ui/button";
import { useUpdateWorkOrder, useWorkOrder } from "@/hooks/useFactoryData";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/ui/dropdownMenu";
import { useFactoryTaskIdentity } from "./factoryTaskContext";

export type TaskFastModeScope = { organizationId: string; factoryId: string; orderId?: string };

export function TaskFastModeMenu({ disabled, ...task }: TaskFastModeScope & { disabled?: boolean }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={disabled}
          className="!rounded-none h-7 gap-1.5 border-0 bg-background px-2 text-xs shadow-none"
        >
          Fast mode
          <ChevronDown className="size-3 shrink-0 opacity-60" aria-hidden />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <TaskFastModeMenuItem {...task} withSeparator={false} />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export function TaskFastModeMenuItem(props: TaskFastModeScope & { withSeparator?: boolean }) {
  const identity = useFactoryTaskIdentity();
  const orderId = props.orderId ?? identity.orderId;
  if (!orderId) return null;
  return <SavedFastMode {...props} orderId={orderId} />;
}

function SavedFastMode({
  organizationId,
  factoryId,
  orderId,
  withSeparator = true,
}: {
  organizationId: string;
  factoryId: string;
  orderId: string;
  withSeparator?: boolean;
}) {
  const order = useWorkOrder(organizationId, factoryId, orderId);
  const update = useUpdateWorkOrder(organizationId, factoryId);
  return (
    <>
      {withSeparator ? <DropdownMenuSeparator /> : null}
      <DropdownMenuCheckboxItem
        checked={order.data?.fastMode === true}
        disabled={!order.data || update.isPending}
        onCheckedChange={(fastMode) => update.mutate({ orderId, fastMode })}
      >
        <span>
          Fast mode
          <span className="block text-xs text-muted-foreground">Uses more of your ChatGPT subscription.</span>
        </span>
      </DropdownMenuCheckboxItem>
    </>
  );
}
