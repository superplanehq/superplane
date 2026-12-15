import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useLocation, useParams } from "react-router";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { LoginLayout } from "./LoginLayout";
import "./CLIAuthorize.css";

type Approval = {
  email: string;
  user_code: string;
  state: "pending" | "approved" | "denied" | "cancelled" | "redeemed" | "revoked";
  organizations: { id: string; name: string }[] | null;
};

type Decision = {
  decision: "approve" | "deny";
  organization_id?: string;
};

class ApprovalError extends Error {
  constructor(
    readonly code: string,
    readonly startUrl?: string,
  ) {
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
    throw new ApprovalError(error?.error ?? "server_error", error?.start_url);
  }
  return response.json();
}

function approvalErrorMessage(error: Error | null): string {
  if (error instanceof ApprovalError) {
    switch (error.code) {
      case "expired_token":
      case "request_closed":
        return "This sign-in request has ended. Run superplane auth login again.";
      case "organization_required":
      case "organization_unavailable":
        return "Select an organization that you can access.";
      case "support_session":
        return "End the support session before you approve a CLI sign-in.";
    }
  }
  return "SuperPlane could not load the sign-in request. Try again.";
}

export function CLIAuthorize() {
  const { requestId = "" } = useParams();
  return <CLIApproval key={requestId} requestId={requestId} />;
}

function CLIApproval({ requestId }: { requestId: string }) {
  const location = useLocation();
  const approval = useQuery({
    queryKey: ["cli-approval", requestId],
    queryFn: ({ signal }) => fetchApproval(requestId, signal),
    retry: false,
  });

  const decision = useMutation({
    mutationFn: (input: Decision) => fetchApproval(requestId, undefined, input),
    onError: (error) => {
      if (!(error instanceof ApprovalError)) {
        return;
      }
      if (error.code === "sso_required" && error.startUrl?.startsWith("/auth/sso/")) {
        window.location.assign(error.startUrl);
      }
      if (error.code === "sign_in_required") {
        window.location.assign(`/login?redirect=${encodeURIComponent(location.pathname)}`);
      }
    },
  });

  const view = decision.data ?? approval.data;
  if (approval.isPending) {
    return <LoginLayout heading="CLI sign-in" subheading="Loading your sign-in request." />;
  }
  if (!view) {
    const ended =
      approval.error instanceof ApprovalError &&
      (approval.error.code === "expired_token" || approval.error.code === "request_closed");
    return (
      <LoginLayout heading="CLI sign-in" subheading={approvalErrorMessage(approval.error)}>
        {!ended && (
          <Button onClick={() => approval.refetch()} disabled={approval.isFetching}>
            Try again
          </Button>
        )}
      </LoginLayout>
    );
  }
  if (view.state === "approved" || view.state === "redeemed") {
    return <LoginLayout heading="You are signed in." subheading="Return to your terminal." />;
  }
  const requestClosed = decision.error instanceof ApprovalError && decision.error.code === "request_closed";
  if (view.state !== "pending" || requestClosed) {
    return <LoginLayout heading="CLI sign-in ended" subheading="Return to your terminal." />;
  }

  return (
    <CLIApprovalForm
      approval={view}
      error={decision.isError ? approvalErrorMessage(decision.error) : null}
      isPending={decision.isPending}
      onDecision={decision.mutate}
    />
  );
}

function CLIApprovalForm({
  approval,
  error,
  isPending,
  onDecision,
}: {
  approval: Approval;
  error: string | null;
  isPending: boolean;
  onDecision: (decision: Decision) => void;
}) {
  const [organizationId, setOrganizationId] = useState("");
  const organizations = approval.organizations ?? [];
  const onlyOrganization = organizations.length === 1 ? organizations[0] : undefined;
  const selected = onlyOrganization?.id ?? organizationId;
  return (
    <LoginLayout heading="Approve CLI sign-in" subheading="Approve only if this code matches your terminal code.">
      <div className="space-y-5">
        <p className="rounded-lg bg-muted px-3 py-3 text-center">
          <code className="font-mono text-2xl font-medium tracking-widest">{approval.user_code}</code>
        </p>

        <div className="space-y-4">
          <dl className="space-y-4 text-sm">
            <div className="space-y-1">
              <dt className="font-mono text-xs font-medium text-muted-foreground">Account</dt>
              <dd className="wrap-anywhere font-medium">{approval.email}</dd>
            </div>
            {onlyOrganization && (
              <div className="space-y-1">
                <dt className="font-mono text-xs font-medium text-muted-foreground">Organization</dt>
                <dd className="wrap-anywhere font-medium">{onlyOrganization.name}</dd>
              </div>
            )}
          </dl>

          {organizations.length > 1 && (
            <div className="space-y-2">
              <Label htmlFor="cli-organization" className="text-muted-foreground dark:text-muted-foreground">
                Organization
              </Label>
              <Select value={organizationId} onValueChange={setOrganizationId}>
                <SelectTrigger
                  id="cli-organization"
                  className="cli-organization-trigger min-h-11 w-full border-border bg-card px-3 text-left text-inherit whitespace-normal focus-visible:ring-0 data-[size=default]:h-auto dark:border-border dark:bg-card dark:text-inherit"
                >
                  <SelectValue placeholder="Select an organization" />
                </SelectTrigger>
                <SelectContent position="popper" className="w-(--radix-select-trigger-width)">
                  {organizations.map((organization) => (
                    <SelectItem key={organization.id} value={organization.id} className="wrap-anywhere">
                      {organization.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          )}

          <p id="cli-approval-permissions" className="text-sm text-muted-foreground">
            {organizations.length === 0
              ? "The CLI can access your SuperPlane account."
              : "The CLI can use your permissions in the selected organization. Create access credentials in the browser."}
          </p>
        </div>

        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}

        <div className="grid grid-cols-2 gap-3 border-t border-border pt-4">
          <Button
            type="button"
            variant="outline"
            className="h-11 px-2"
            disabled={isPending}
            onClick={() => onDecision({ decision: "deny" })}
          >
            Deny sign-in
          </Button>
          <Button
            type="button"
            className="cli-approve-button h-11 px-2"
            aria-describedby="cli-approval-permissions"
            disabled={isPending || (organizations.length > 0 && !selected)}
            onClick={() => onDecision({ decision: "approve", organization_id: selected || undefined })}
          >
            Approve sign-in
          </Button>
        </div>
      </div>
    </LoginLayout>
  );
}
