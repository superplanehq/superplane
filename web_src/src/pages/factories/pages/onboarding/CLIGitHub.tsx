import type { MeDescribeVcsProviderOnboardingResponse } from "@/api-client";
import { Button } from "@/components/ui/button";
import { FirstRunHeading, FirstRunShell } from "./first-run/FirstRunShell";
import { FirstRunSignedInAsLine } from "./first-run/FirstRunSignedInAsLine";
import { FirstRunStepper } from "./first-run/FirstRunStepper";
import { sphereFor } from "./first-run/firstRunSphereFor";
import { findOrganization, ownerOfRepository } from "./first-run/githubOrganizations";

export function CLIGitHub({
  provider = "github",
  data,
  requested,
  organization,
  connected,
  busy,
  billing,
  message,
  onBack,
  onConnect,
  onSwitch,
  onGrant,
  onContinue,
}: {
  provider?: "github" | "bitbucket";
  data: MeDescribeVcsProviderOnboardingResponse;
  requested?: string;
  organization?: string;
  connected: boolean;
  busy: boolean;
  billing: boolean;
  message?: string;
  onBack?: () => void;
  onConnect: () => void;
  onSwitch: (id: string) => void;
  onGrant: () => void;
  onContinue?: () => void;
}) {
  const { label, pending, waiting, connectLabel, title, steps, accountKey } = describeCLIGitHub({
    provider,
    data,
    requested,
    connected,
  });
  return (
    <FirstRunShell
      testId={waiting ? "cli-github-waiting" : "cli-github"}
      visual="preview"
      chrome={{ stepIndex: 0, stepCount: billing ? 2 : 1, onBack }}
      sphere={sphereFor(connected ? "choose" : "connect", requested ?? null)}
      busy={busy}
    >
      <div className="[overflow-wrap:anywhere]">
        <FirstRunHeading headline={title}>
          {organization && (
            <p>
              SuperPlane organization · <strong>{organization}</strong>
            </p>
          )}
          <CLIGitHubDescription
            waiting={waiting}
            requested={requested}
            pending={pending}
            label={label}
            providerConfigured={data.providerConfigured}
          />
          {connected && (
            <CLIGitHubIdentity
              data={data}
              provider={provider}
              accountKey={accountKey}
              label={label}
              busy={busy}
              onSwitch={onSwitch}
              onConnect={onConnect}
            />
          )}
        </FirstRunHeading>
      </div>
      <div className="mt-8 space-y-4">
        {message && <p role="status">{message}</p>}
        <FirstRunStepper steps={steps} current={connected ? "access" : "connect"}>
          <Button
            className="w-full"
            size="sm"
            disabled={busy}
            data-testid={connected ? "cli-grant-access" : `cli-connect-${provider}`}
            onClick={connected ? onGrant : onConnect}
          >
            {connected ? `Grant access on ${label}` : connectLabel}
          </Button>
        </FirstRunStepper>
        {onContinue && (
          <Button className="w-full" disabled={busy} onClick={onContinue}>
            Continue in terminal
          </Button>
        )}
      </div>
    </FirstRunShell>
  );
}

function CLIGitHubDescription({
  waiting,
  requested,
  pending,
  label,
  providerConfigured,
}: {
  waiting: boolean;
  requested?: string;
  pending: string[];
  label: string;
  providerConfigured?: boolean;
}) {
  if (waiting) {
    return (
      <p role="status">
        A GitHub organization owner must approve access for {requested ?? pending.join(", ")}. SuperPlane checks for
        approval automatically.
      </p>
    );
  }
  return (
    <p>
      {providerConfigured
        ? `Give SuperPlane access to your ${label} repository.`
        : "Create a GitHub App for this SuperPlane installation."}{" "}
      {!requested && "Choose the repository in your terminal."}
    </p>
  );
}

function describeCLIGitHub({
  provider,
  data,
  requested,
  connected,
}: {
  provider: "github" | "bitbucket";
  data: MeDescribeVcsProviderOnboardingResponse;
  requested?: string;
  connected: boolean;
}) {
  const label = provider === "bitbucket" ? "Bitbucket" : "GitHub";
  const pending = (data.pendingRequests ?? []).flatMap((request) =>
    request.accountLogin ? [request.accountLogin] : [],
  );
  const waiting =
    provider === "github" &&
    connected &&
    (requested ? Boolean(findOrganization(pending, ownerOfRepository(requested))) : pending.length > 0);
  const connectLabel = provider === "github" && !data.providerConfigured ? "Create a GitHub App" : `Connect ${label}`;
  const title = waiting ? "Waiting for approval" : requested ? `Connect ${requested}` : "Connect your repository";
  const steps = [
    { id: "connect", label: connectLabel },
    { id: "access", label: "Repository access" },
    { id: "terminal", label: "Continue in your terminal" },
  ];
  const accountKey = provider === "bitbucket" ? ("providerUserId" as const) : ("userId" as const);
  return { label, pending, waiting, connectLabel, title, steps, accountKey };
}

function CLIGitHubIdentity({
  data,
  provider,
  accountKey,
  label,
  busy,
  onSwitch,
  onConnect,
}: {
  data: MeDescribeVcsProviderOnboardingResponse;
  provider: "github" | "bitbucket";
  accountKey: "providerUserId" | "userId";
  label: string;
  busy: boolean;
  onSwitch: (id: string) => void;
  onConnect: () => void;
}) {
  const identity = data.identity;
  if (!identity?.login) {
    return null;
  }
  return (
    <FirstRunSignedInAsLine
      login={identity.login}
      activeKey={identity[accountKey] ?? ""}
      identities={(data.identities ?? []).map((item) => ({
        key: item[accountKey] ?? "",
        login: item.login ?? "",
      }))}
      disabled={busy}
      signedInPrefix={`${label} account `}
      signedInSuffix=""
      connectAnotherLabel={`Connect another ${label} account`}
      testIds={{
        signedInAs: `first-run-${provider}-signed-in-as`,
        switchAccount: `first-run-switch-${provider}-account`,
      }}
      onSelectIdentity={onSwitch}
      onConnectAnotherAccount={onConnect}
    />
  );
}
