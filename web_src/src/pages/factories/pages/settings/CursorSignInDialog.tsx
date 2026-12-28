import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { LoadingButton } from "@/components/ui/loading-button";

export function CursorSignInDialog({
  open,
  available,
  loginUrl,
  canceling,
  error,
  onClose,
  onCancel,
}: {
  open: boolean;
  available: boolean;
  loginUrl?: string;
  canceling: boolean;
  error?: string;
  onClose: () => void;
  onCancel?: () => void;
}) {
  return (
    <Dialog open={open} onOpenChange={onClose}>
      <DialogContent showCloseButton={false}>
        <DialogHeader>
          <DialogTitle>Sign in to Grok Build</DialogTitle>
          <DialogDescription>
            {signInInstructions(available, loginUrl)} Closing this view does not cancel sign-in.
          </DialogDescription>
        </DialogHeader>
        {error ? (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        ) : null}
        <DialogFooter>
          <DialogClose asChild>
            <Button variant="outline">Close</Button>
          </DialogClose>
          {onCancel && (
            <LoadingButton variant="outline" loading={canceling} onClick={onCancel}>
              Cancel sign-in
            </LoadingButton>
          )}
          {available && loginUrl ? (
            <Button asChild>
              <a href={loginUrl} target="_blank" rel="noopener noreferrer">
                Open Grok Build
              </a>
            </Button>
          ) : null}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function signInInstructions(available: boolean, loginUrl?: string) {
  if (!available) return "Grok Build sign-in is unavailable.";
  if (!loginUrl) return "Wait for the Grok Build sign-in link.";
  return "Sign in to Grok Build in a new tab. Then return here.";
}
