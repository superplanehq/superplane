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
  loginUrl,
  canceling,
  error,
  onClose,
  onCancel,
}: {
  open: boolean;
  loginUrl?: string;
  canceling: boolean;
  error?: string;
  onClose: () => void;
  onCancel: () => void;
}) {
  return (
    <Dialog open={open} onOpenChange={onClose}>
      <DialogContent showCloseButton={false}>
        <DialogHeader>
          <DialogTitle>Sign in to Cursor</DialogTitle>
          <DialogDescription>
            {loginUrl ? "Sign in to Cursor in a new tab. Then return here." : "Wait for the Cursor sign-in link."}{" "}
            Closing this view does not cancel sign-in.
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
          <LoadingButton variant="outline" loading={canceling} onClick={onCancel}>
            Cancel sign-in
          </LoadingButton>
          {loginUrl ? (
            <Button asChild>
              <a href={loginUrl} target="_blank" rel="noopener noreferrer">
                Open Cursor
              </a>
            </Button>
          ) : null}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
