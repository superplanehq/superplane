import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { ClaudeSignIn } from "./ClaudeSignIn";
import { claudeConnectionReady, type ClaudeConnection } from "./useClaudeConnection";

export function ClaudeConnectionDialog({
  claude,
  open,
  onOpenChange,
}: {
  claude: ClaudeConnection;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const connection = claude.query.data;
  const ready = claudeConnectionReady(connection);
  const signingIn = connection?.status === "pending";

  const close = () => {
    if (signingIn && !ready) claude.cancel.mutate();
    onOpenChange(false);
  };

  return (
    <Dialog open={open} onOpenChange={(next) => (next ? onOpenChange(true) : close())}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Connect Claude Code</DialogTitle>
          <DialogDescription>Connect once to use Claude Code across this organization’s workspaces.</DialogDescription>
        </DialogHeader>
        <ClaudeSignIn claude={claude} />
        <DialogFooter>
          <Button type="button" variant="outline" onClick={close}>
            {ready ? "Done" : "Close"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
