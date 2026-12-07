import type { MeClaudeConnection } from "@/api-client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { LoadingButton } from "@/components/ui/loading-button";
import { getApiErrorMessage } from "@/lib/errors";
import { ExternalLink, Loader2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { claudeSignInPhase, formatClaudeExpiry } from "./claudeConnectionState";
import type { ClaudeConnection } from "./useClaudeConnection";

function CodeForm({ claude, connection }: { claude: ClaudeConnection; connection: MeClaudeConnection }) {
  const [code, setCode] = useState("");
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (code.trim() === "") return;
    claude.submitCode.mutate(code.trim(), { onSuccess: () => setCode("") });
  };
  return (
    <form className="space-y-4" onSubmit={submit} data-testid="claude-sign-in-code">
      <ol className="list-decimal space-y-1 pl-5">
        <li>Open Claude and sign in with your Claude subscription.</li>
        <li>Approve the access. Claude then shows a code.</li>
        <li>Paste the code here.</li>
      </ol>
      <Button asChild className="w-full">
        <a href={connection.authorizeUrl} target="_blank" rel="noreferrer">
          Open Claude
          <ExternalLink className="size-4" aria-hidden />
        </a>
      </Button>
      <div className="space-y-1.5">
        <Label htmlFor="claude-authorization-code">Code from Claude</Label>
        <Input
          id="claude-authorization-code"
          className="ph-no-capture font-mono"
          autoComplete="off"
          spellCheck={false}
          value={code}
          onChange={(event) => setCode(event.target.value)}
          placeholder="Paste the code"
        />
      </div>
      {claude.submitCode.isError ? (
        <p role="alert">
          {getApiErrorMessage(claude.submitCode.error, "SuperPlane could not send the code. Try again.")}
        </p>
      ) : null}
      <LoadingButton type="submit" disabled={code.trim() === ""} loading={claude.submitCode.isPending}>
        Submit code
      </LoadingButton>
    </form>
  );
}

function Waiting({ message }: { message: string }) {
  return (
    <div className="flex items-center gap-2 text-muted-foreground" role="status">
      <Loader2 className="size-4 shrink-0 animate-spin" aria-hidden />
      <p>{message}</p>
    </div>
  );
}

function StartSignIn({ claude, connection }: { claude: ClaudeConnection; connection?: MeClaudeConnection }) {
  return (
    <LoadingButton
      type="button"
      loading={claude.start.isPending}
      loadingText="Starting a runner..."
      disabled={connection?.eligible === false}
      onClick={() => claude.start.mutate()}
    >
      {connection?.error ? "Try again" : "Start sign-in"}
    </LoadingButton>
  );
}

function ReadySignIn({ connection }: { connection?: MeClaudeConnection }) {
  return (
    <p role="status">
      Connected. The connection is valid until {formatClaudeExpiry(connection?.expiresAt) || "next year"}.
    </p>
  );
}

/**
 * Runner sign-in: SuperPlane runs `claude setup-token` on a runner, shows its
 * sign-in link, and sends the pasted code back to it.
 */
export function ClaudeSignIn({ claude }: { claude: ClaudeConnection }) {
  const connection = claude.query.data;
  const phase = claudeSignInPhase(connection);
  const inProgress = phase === "starting" || phase === "code" || phase === "verifying";
  return (
    <div className="space-y-4 text-sm" data-testid="claude-sign-in">
      {connection?.error ? <p role="alert">{connection.error}</p> : null}
      {phase === "start" ? <StartSignIn claude={claude} connection={connection} /> : null}
      {phase === "starting" ? <Waiting message="Starting a runner... This can take a minute." /> : null}
      {phase === "code" && connection ? <CodeForm claude={claude} connection={connection} /> : null}
      {phase === "verifying" ? <Waiting message="Verifying the code with Claude..." /> : null}
      {phase === "ready" ? <ReadySignIn connection={connection} /> : null}
      {inProgress ? (
        <LoadingButton
          type="button"
          variant="outline"
          loading={claude.cancel.isPending}
          onClick={() => claude.cancel.mutate()}
        >
          Cancel sign-in
        </LoadingButton>
      ) : null}
    </div>
  );
}
