import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { useClaudeConnectionSetup } from "./useClaudeConnectionSetup";
import { ClaudeSignIn } from "./ClaudeSignIn";
import type { ClaudeConnection } from "./useClaudeConnection";

export function ClaudeConnectionDialog({
  claude,
  open,
  onOpenChange,
  onConnected,
}: {
  claude: ClaudeConnection;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onConnected?: () => void;
}) {
  const { ready, busy, cancelSetup } = useClaudeConnectionSetup(claude, open, onConnected);
  const close = async () => {
    if (await cancelSetup()) onOpenChange(false);
  };

  return (
    <Dialog open={open} onOpenChange={(next) => (next ? onOpenChange(true) : close())}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Connect Claude Code</DialogTitle>
          <DialogDescription>Connect once to use Claude Code across this organization’s workspaces.</DialogDescription>
        </DialogHeader>
        <ClaudeSignIn claude={claude} inDialog />
        {claude.query.data?.status !== "pending" ? (
          <DialogFooter>
            <Button type="button" variant="outline" disabled={busy} onClick={close}>
              {ready ? "Done" : "Close"}
            </Button>
          </DialogFooter>
        ) : null}
      </DialogContent>
    </Dialog>
  );
}
