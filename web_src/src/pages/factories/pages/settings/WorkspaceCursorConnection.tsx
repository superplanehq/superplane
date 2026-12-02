import { Button } from "@/components/ui/button";
import type { useCursorConnection } from "@/hooks/useCursorConnection";

export function WorkspaceCursorConnection({ connection }: { connection: ReturnType<typeof useCursorConnection> }) {
  const connected = connection.status === "connected";
  const pending = connection.status === "pending";
  return (
    <section className="space-y-3" aria-label="Your Cursor connection">
      <p role="status" className="text-sm">
        {connected
          ? "Your Cursor account is connected."
          : pending
            ? "Finish signing in to connect your Cursor account."
            : "Connect your Cursor account to run Composer 2.5 on tasks assigned to you."}
      </p>
      {connection.error && (
        <p role="alert" className="text-sm">
          {connection.error}
        </p>
      )}
      <div className="flex gap-2">
        {pending && connection.loginUrl && (
          <Button asChild size="sm">
            <a href={connection.loginUrl} target="_blank" rel="noopener noreferrer">
              Sign in to Cursor
            </a>
          </Button>
        )}
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={!connection.available || connection.busy}
          onClick={() => connection.update(connected || pending ? "disconnect" : "connect")}
        >
          {connected ? "Disconnect Cursor" : pending ? "Cancel sign-in" : "Connect Cursor"}
        </Button>
      </div>
    </section>
  );
}
