import { Button } from "@/components/ui/button";

export function ClaudeSubscriptionAccessNotice({ message, retry }: { message?: string; retry?: () => void }) {
  return (
    <div role="status" className="text-sm text-muted-foreground">
      {message}{" "}
      {retry ? (
        <Button type="button" variant="link" onClick={retry}>
          Try again
        </Button>
      ) : null}
    </div>
  );
}
