import type { ComponentProps } from "react";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { useCursorConnectionSetup } from "@/hooks/useCursorConnectionSetup";
import { CursorConnectionSetupContent } from "./CursorConnectionSetup";
import type { SubscriptionProvider } from "@/lib/subscriptionAssignment";
import { ClaudeConnectionDialog } from "../claude/ClaudeConnectionDialog";
import { useClaudeConnection } from "../claude/useClaudeConnection";
import { CodexConnectionSetupDialog } from "../codex/CodexConnectionSetupDialog";

type SetupProps = ComponentProps<typeof CodexConnectionSetupDialog>;

export function SubscriptionConnectionSetupDialog({
  provider,
  ...props
}: SetupProps & { provider: SubscriptionProvider }) {
  if (provider === "cursor") return props.open ? <CursorSetup {...props} /> : null;
  if (provider === "claude") return <ClaudeSetup {...props} />;
  return <CodexConnectionSetupDialog {...props} />;
}

function CursorSetup({ organizationId, factoryId, onOpenChange, onConnected }: SetupProps) {
  const setup = useCursorConnectionSetup(organizationId, true, true);
  const close = () => onOpenChange(false);
  const dismiss = async () => {
    if (setup.opening || setup.change.isPending) return;
    if (await setup.cancelSetup()) close();
  };
  return (
    <Dialog open onOpenChange={(open) => !open && void dismiss()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Connect Grok Build</DialogTitle>
          <DialogDescription>
            Connect your Grok Build subscription for this organization’s workspaces.
          </DialogDescription>
        </DialogHeader>
        <CursorConnectionSetupContent
          organizationId={organizationId}
          factoryId={factoryId}
          setup={setup}
          onConnected={() => (onConnected ? void onConnected() : close())}
          onCancel={close}
        />
      </DialogContent>
    </Dialog>
  );
}

function ClaudeSetup({ organizationId, open, onOpenChange, onConnected }: SetupProps) {
  const claude = useClaudeConnection(organizationId, open);
  return <ClaudeConnectionDialog claude={claude} open={open} onOpenChange={onOpenChange} onConnected={onConnected} />;
}
