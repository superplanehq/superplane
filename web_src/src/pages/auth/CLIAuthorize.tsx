import { useState, type FormEvent } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useParams } from "react-router";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { formatAbsolute } from "@/lib/datetime";
import { LoginLayout } from "./LoginLayout";
import "./CLIAuthorize.css";

type OrganizationChoice = { id: string; name: string; slug: string };

type Approval = {
  account_id: string;
  email: string;
  requested_at: string;
  state: "pending" | "approved" | "denied" | "cancelled" | "redeemed" | "revoked";
  organizations: OrganizationChoice[] | null;
};

type Decision = { account_id: string } & (
  | { decision: "approve"; organization_id: string; user_code: string }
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
  return (
    error instanceof ApprovalError && ["expired_token", "request_closed", "new_request_required"].includes(error.code)
  );
}

function requiresFreshApproval(error: Error): boolean {
  return (
    error instanceof ApprovalError &&
    ["account_changed", "organization_required", "organization_unavailable"].includes(error.code)
  );
}

function approvalErrorMessage(error: Error | null): string {
  if (error instanceof ApprovalError) {
    switch (error.code) {
      case "account_changed":
        return "Your account changed. Check the account and enter your terminal code again.";
      case "organization_required":
      case "organization_unavailable":
        return "Select an organization that you can access.";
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

function organizationLabel(organization: OrganizationChoice) {
  return `${organization.name} (${organization.slug})`;
}

function CLIOrganizationSelect({
  organizations,
  value,
  disabled,
  onChange,
}: {
  organizations: OrganizationChoice[];
  value: string;
  disabled: boolean;
  onChange: (value: string) => void;
}) {
  return (
    <div className="space-y-2">
      <Label htmlFor="cli-organization" className="text-muted-foreground dark:text-muted-foreground">
        Organization
      </Label>
      <Select value={value} onValueChange={onChange} disabled={disabled}>
        <SelectTrigger
          id="cli-organization"
          className="cli-organization-trigger min-h-11 w-full border-border bg-card px-3 text-left text-inherit whitespace-normal focus-visible:ring-0 data-[size=default]:h-auto dark:border-border dark:bg-card dark:text-inherit"
        >
          <SelectValue placeholder="Select an organization" />
        </SelectTrigger>
        <SelectContent position="popper" className="w-(--radix-select-trigger-width)">
          {organizations.map((organization) => (
            <SelectItem key={organization.id} value={organization.id} className="wrap-anywhere">
              {organizationLabel(organization)}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  );
}

type ApprovalFormProps = {
  approval: Approval;
  error: string | null;
  isPending: boolean;
  onDecision: (decision: Decision) => void;
};

function CLIApprovalForm({ approval, error, isPending, onDecision }: ApprovalFormProps) {
  const [organizationId, setOrganizationId] = useState("");
  const [terminalCode, setTerminalCode] = useState("");
  const organizations = approval.organizations ?? [];
  const onlyOrganization = organizations.length === 1 ? organizations[0] : undefined;
  const selected = onlyOrganization ?? organizations.find((organization) => organization.id === organizationId);
  const hasOrganizations = organizations.length > 0;
  const userCode = terminalCode.trim();
  const canApprove = !isPending && selected !== undefined && userCode !== "";

  const approve = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!canApprove) {
      return;
    }
    onDecision({
      decision: "approve",
      account_id: approval.account_id,
      organization_id: selected.id,
      user_code: userCode,
    });
  };

  return (
    <LoginLayout
      heading={hasOrganizations ? "Approve CLI sign-in" : "CLI sign-in"}
      subheading={
        hasOrganizations
          ? "Approve only a sign-in request you started in your terminal."
          : "You need an organization to sign in to the CLI."
      }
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
          {onlyOrganization && (
            <div className="space-y-1">
              <dt className="font-mono text-xs font-medium text-muted-foreground">Organization</dt>
              <dd className="wrap-anywhere font-medium">{organizationLabel(onlyOrganization)}</dd>
            </div>
          )}
        </dl>

        {organizations.length > 1 && (
          <CLIOrganizationSelect
            organizations={organizations}
            value={selected?.id ?? ""}
            disabled={isPending}
            onChange={setOrganizationId}
          />
        )}

        {hasOrganizations ? (
          <>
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
              The CLI can use your permissions in the selected organization.
            </p>
          </>
        ) : (
          <p className="text-sm text-muted-foreground">
            <Link to="/onboarding" className="underline underline-offset-2">
              Create an organization
            </Link>{" "}
            in your browser or ask an organization admin for an invitation. Then run <code>superplane auth login</code>{" "}
            again.
          </p>
        )}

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
          {hasOrganizations && (
            <Button
              type="submit"
              className="h-11 flex-1 px-2"
              aria-describedby="cli-approval-permissions"
              disabled={!canApprove}
            >
              Approve sign-in
            </Button>
          )}
        </div>
      </form>
    </LoginLayout>
  );
}
