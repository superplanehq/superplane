import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";

export function GitHubAppSetupPageLink({ href }: { href: string }) {
  return (
    <div className="space-y-2 text-sm">
      <p>Continue GitHub App setup from the integration page.</p>
      <Button asChild>
        <a href={href}>Open integration page</a>
      </Button>
    </div>
  );
}

export function GitHubAppSetupPageDialog({
  open,
  onOpenChange,
  href,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  href: string;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>GitHub App setup</DialogTitle>
        </DialogHeader>
        <GitHubAppSetupPageLink href={href} />
      </DialogContent>
    </Dialog>
  );
}
