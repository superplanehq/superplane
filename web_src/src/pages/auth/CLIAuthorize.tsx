import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useLocation, useParams } from "react-router";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { LoginLayout } from "./LoginLayout";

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
  const [organizationId, setOrganizationId] = useState("");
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

  const organizations = view.organizations ?? [];
  const selected = organizations.length === 1 ? organizations[0].id : organizationId;
  return (
    <LoginLayout heading="Approve CLI sign-in" subheading="Confirm that this code matches the code in your terminal.">
      <p className="rounded-md border px-4 py-3 text-center font-mono text-2xl tracking-widest">{view.user_code}</p>
      <dl className="space-y-3 text-sm">
        <div>
          <dt className="font-medium">Account</dt>
          <dd className="break-words">{view.email}</dd>
        </div>
        {organizations.length === 1 && (
          <div>
            <dt className="font-medium">Organization</dt>
            <dd>{organizations[0].name}</dd>
          </div>
        )}
      </dl>

      {organizations.length > 1 && (
        <div className="space-y-2">
          <Label htmlFor="cli-organization">Organization</Label>
          <Select value={organizationId} onValueChange={setOrganizationId}>
            <SelectTrigger id="cli-organization" className="w-full">
              <SelectValue placeholder="Select an organization" />
            </SelectTrigger>
            <SelectContent>
              {organizations.map((organization) => (
                <SelectItem key={organization.id} value={organization.id}>
                  {organization.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
      )}

      <p className="text-sm">
        {organizations.length === 0
          ? "The CLI can access your SuperPlane account."
          : "The CLI can use your permissions in the selected organization. Create access credentials in the browser."}
      </p>
      {decision.isError && (
        <p role="alert" className="text-sm text-destructive">
          {approvalErrorMessage(decision.error)}
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        <Button
          disabled={decision.isPending || (organizations.length > 0 && !selected)}
          onClick={() => decision.mutate({ decision: "approve", organization_id: selected || undefined })}
        >
          Approve sign-in
        </Button>
        <Button variant="outline" disabled={decision.isPending} onClick={() => decision.mutate({ decision: "deny" })}>
          Deny sign-in
        </Button>
      </div>
    </LoginLayout>
  );
}
