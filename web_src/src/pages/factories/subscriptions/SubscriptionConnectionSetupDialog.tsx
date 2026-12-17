import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState, type ComponentProps } from "react";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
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
  const mounted = useRef(false);
  const dismissing = useRef(false);
  const [dismissRequested, setDismissRequested] = useState(false);
  const setup = useCursorConnectionSetup(
    organizationId,
    true,
    true,
    () => mounted.current && !dismissing.current,
    () => !mounted.current,
  );
  useLayoutEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const busy = setup.change.isPending || (setup.opening && setup.query.isFetching);
  const requestDismissal = () => {
    if (dismissing.current) return;
    dismissing.current = true;
    setDismissRequested(true);
  };
  const finishDismissal = useEffectEvent(async () => {
    setDismissRequested(false);
    if (await setup.cancelSetup()) onOpenChange(false);
    else dismissing.current = false;
  });
  useEffect(() => {
    if (dismissRequested && !busy) void finishDismissal();
  }, [dismissRequested, busy]);

  return (
    <Dialog
      open
      onOpenChange={(nextOpen) => {
        if (!nextOpen) requestDismissal();
      }}
    >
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
          onConnected={() => {
            if (dismissing.current) return;
            if (onConnected) void onConnected();
            else onOpenChange(false);
          }}
          onCancel={requestDismissal}
        />
        {setup.retryingCancellation && setup.change.isError && (
          <div className="flex justify-end">
            <Button variant="outline" onClick={() => onOpenChange(false)}>
              Close without canceling
            </Button>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}

function ClaudeSetup({ organizationId, open, onOpenChange, onConnected }: SetupProps) {
  const claude = useClaudeConnection(organizationId, open);
  return <ClaudeConnectionDialog claude={claude} open={open} onOpenChange={onOpenChange} onConnected={onConnected} />;
}
