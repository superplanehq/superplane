import { useState, type FormEvent } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useParams } from "react-router";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { formatAbsolute } from "@/lib/datetime";
import { LoginLayout } from "./LoginLayout";

type Approval = {
  account_id: string;
  email: string;
  requested_at: string;
  state: "pending" | "approved" | "denied" | "cancelled" | "redeemed" | "revoked";
};

type Decision = { account_id: string } & (
  | { decision: "approve"; user_code: string }
  | { decision: "deny" }
);

class ApprovalError extends Error {
  constructor(readonly code: string) {
    super(code);
  }
}

async function fetchApproval(requestId: string, signal?: AbortSignal, decision?: Decision): Promise<Approval> {
  const response = await fetch(`/account/cli/authorize/${encodeURIComponent(requestId)}`, {
    signal,
    ...(decision && {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(decision),
    }),
  });
  if (!response.ok) {
    const error = await response.json().catch(() => null);
    throw new ApprovalError(error?.error ?? "server_error");
  }
  return response.json();
}

function isClosedRequest(error: Error | null): boolean {
  return error instanceof ApprovalError && ["expired_token", "request_closed"].includes(error.code);
}

function requiresFreshApproval(error: Error): boolean {
  return error instanceof ApprovalError && error.code === "account_changed";
}

function approvalErrorMessage(error: Error | null): string {
  if (error instanceof ApprovalError) {
    switch (error.code) {
      case "account_changed":
        return "Your account changed. Check the account and enter your terminal code again.";
      case "invalid_user_code":
        return "The code did not match. Check your terminal and try again.";
      case "support_session":
        return "End the support session before you approve a CLI sign-in.";
    }
  }
  return "SuperPlane could not complete the request. Try again.";
}

export function CLIAuthorize() {
  const { requestId = "" } = useParams();
  return <CLIApproval key={requestId} requestId={requestId} />;
}

function CLIApproval({ requestId }: { requestId: string }) {
  const [formVersion, setFormVersion] = useState(0);
  const approval = useQuery({
    queryKey: ["cli-approval", requestId],
    queryFn: ({ signal }) => fetchApproval(requestId, signal),
    retry: false,
  });

  const decision = useMutation({
    mutationFn: (input: Decision) => fetchApproval(requestId, undefined, input),
    onError: async (error) => {
      if (requiresFreshApproval(error)) {
        setFormVersion((version) => version + 1);
        await approval.refetch();
      }
    },
  });

  const view = decision.data ?? approval.data;
  if (view?.state === "approved" || view?.state === "redeemed") {
    return <LoginLayout heading="You are signed in." subheading="Return to your terminal." />;
  }
  if (isClosedRequest(approval.error) || isClosedRequest(decision.error)) {
    return (
      <LoginLayout heading="CLI sign-in ended" subheading="Run superplane auth login again to start a new request." />
    );
  }
  if (view && view.state !== "pending") {
    return <LoginLayout heading="CLI sign-in ended" subheading="Return to your terminal." />;
  }
  if (approval.isPending) {
    return <LoginLayout heading="CLI sign-in" subheading="Loading your sign-in request." />;
  }
  if (!view || approval.isError) {
    return (
      <LoginLayout heading="CLI sign-in" subheading={approvalErrorMessage(approval.error)}>
        <Button onClick={() => approval.refetch()} disabled={approval.isFetching}>
          Try again
        </Button>
      </LoginLayout>
    );
  }

  return (
    <CLIApprovalForm
      key={`${view.account_id}:${formVersion}`}
      approval={view}
      error={decision.isError ? approvalErrorMessage(decision.error) : null}
      isPending={decision.isPending || approval.isFetching}
      onDecision={decision.mutate}
    />
  );
}

type ApprovalFormProps = {
  approval: Approval;
  error: string | null;
  isPending: boolean;
  onDecision: (decision: Decision) => void;
};

function CLIApprovalForm({ approval, error, isPending, onDecision }: ApprovalFormProps) {
  const [terminalCode, setTerminalCode] = useState("");
  const userCode = terminalCode.trim();
  const canApprove = !isPending && userCode !== "";

  const approve = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!canApprove) {
      return;
    }
    onDecision({ decision: "approve", account_id: approval.account_id, user_code: userCode });
  };

  return (
    <LoginLayout
      heading="Approve CLI sign-in"
      subheading="Approve only a sign-in request you started in your terminal."
    >
      <form className="space-y-5" onSubmit={approve}>
        <dl className="space-y-4 text-sm">
          <div className="space-y-1">
            <dt className="font-mono text-xs font-medium text-muted-foreground">Account</dt>
            <dd className="wrap-anywhere font-medium">{approval.email}</dd>
          </div>
          <div className="space-y-1">
            <dt className="font-mono text-xs font-medium text-muted-foreground">Request time</dt>
            <dd className="font-medium">
              <time dateTime={approval.requested_at}>{formatAbsolute(approval.requested_at)}</time>
            </dd>
          </div>
        </dl>

        <div className="space-y-2">
          <Label htmlFor="cli-terminal-code" className="text-muted-foreground dark:text-muted-foreground">
            Terminal code
          </Label>
          <Input
            id="cli-terminal-code"
            autoCapitalize="characters"
            autoComplete="off"
            spellCheck={false}
            value={terminalCode}
            onChange={(event) => setTerminalCode(event.target.value)}
            disabled={isPending}
          />
        </div>
        <p id="cli-approval-permissions" className="text-sm text-muted-foreground">
          The terminal can use this account&apos;s current and future organization memberships while the session remains
          valid. Organization permissions and SSO still apply to each request. You do not need an organization to sign
          in.
        </p>

        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}

        <div className="flex gap-3 border-t border-border pt-4">
          <Button
            type="button"
            variant="outline"
            className="h-11 flex-1 px-2"
            disabled={isPending}
            onClick={() => onDecision({ decision: "deny", account_id: approval.account_id })}
          >
            Deny sign-in
          </Button>
          <Button
            type="submit"
            className="h-11 flex-1 px-2"
            aria-describedby="cli-approval-permissions"
            disabled={!canApprove}
          >
            Approve sign-in
          </Button>
        </div>
      </form>
    </LoginLayout>
  );
}
