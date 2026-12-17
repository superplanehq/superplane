import type { ComponentProps } from "react";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { CursorConnectionSetup } from "./CursorConnectionSetup";
import type { SubscriptionProvider } from "@/lib/subscriptionAssignment";
import { ClaudeConnectionDialog } from "../claude/ClaudeConnectionDialog";
import { useClaudeConnection } from "../claude/useClaudeConnection";
import { CodexConnectionSetupDialog } from "../codex/CodexConnectionSetupDialog";

type SetupProps = ComponentProps<typeof CodexConnectionSetupDialog>;

export function SubscriptionConnectionSetupDialog({
  provider,
  ...props
}: SetupProps & { provider: SubscriptionProvider }) {
  if (provider === "cursor") {
    return (
      <Dialog open={props.open} onOpenChange={props.onOpenChange}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Connect Grok Build</DialogTitle>
            <DialogDescription>
              Connect your Grok Build subscription for this organization’s workspaces.
            </DialogDescription>
          </DialogHeader>
          {props.open && (
            <CursorConnectionSetup
              organizationId={props.organizationId}
              factoryId={props.factoryId}
              onConnected={() => (props.onConnected ? void props.onConnected() : props.onOpenChange(false))}
              onCancel={() => props.onOpenChange(false)}
            />
          )}
        </DialogContent>
      </Dialog>
    );
  }
  if (provider === "claude") return <ClaudeSetup {...props} />;
  return <CodexConnectionSetupDialog {...props} />;
}

function ClaudeSetup({ organizationId, open, onOpenChange, onConnected }: SetupProps) {
  const claude = useClaudeConnection(organizationId, open);
  return <ClaudeConnectionDialog claude={claude} open={open} onOpenChange={onOpenChange} onConnected={onConnected} />;
}
