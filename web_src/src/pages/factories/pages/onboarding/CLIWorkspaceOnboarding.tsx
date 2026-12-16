import { useCallback, useEffect, useState } from "react";
import { useParams } from "react-router";
import { Button } from "@/components/ui/button";
import { PermissionsProvider } from "@/contexts/PermissionsProvider";
import { linkedAccountConnectHref } from "@/lib/accountSettings";
import { startPublicGitHubAppCreate } from "@/lib/githubAppManifest";
import { organizationSettingsSectionPath } from "../../lib/factoryPagePaths";
import { FirstRunCardScreenHost } from "./FirstRunCardScreenHost";
import { FirstRunConnectScreen } from "./first-run/FirstRunConnectScreen";
import { FirstRunChooseScreen } from "./first-run/FirstRunChooseScreen";
import { FirstRunHeading, FirstRunShell } from "./first-run/FirstRunShell";
import { useGitHubInstallationChecks, useGitHubOnboarding } from "./useGitHubOnboarding";
import { useOnboardingCardStep } from "./useOnboardingCardStep";

type Setup = {
  status: "pending" | "ready" | "cancelled";
  organization_id: string;
  repository?: string;
  repository_access_required: boolean;
  billing_required: boolean;
  install_url?: string;
};
type Decision = { repository?: string; cancel?: boolean; install?: boolean };

const errors: Record<string, string> = {
  request_unavailable: "Open the latest setup link with the account you used in the terminal.",
  expired: "This link expired. Run superplane workspace init again.",
  cancelled: "You cancelled setup. Run superplane workspace init again.",
  sign_in_required: "Sign in again with superplane auth login.",
  organization_unavailable: "You no longer have access to this organization.",
  organization_suspended: "This organization is suspended. Contact your organization admin.",
  sso_required: "Sign in with your organization’s SSO provider and run superplane auth login again.",
  permission_denied: "Ask your organization admin for permission to create and update workspaces.",
  installation_unavailable: "SuperPlane could not start GitHub App installation. Check the GitHub App settings.",
  account_name_required: "Add a name to your SuperPlane account and try again.",
  setup_unavailable: "Ask your organization admin to check workspace access.",
  select_organization: "Your memberships changed. Run superplane workspace init to select an organization.",
  organization_limit: "You reached the organization limit. Contact your installation admin.",
};

async function advance(id: string, decision: Decision): Promise<Setup> {
  const response = await fetch("/account/cli/workspace-onboarding/" + encodeURIComponent(id), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(decision),
  });
  const result = await response.json();
  if (!response.ok) throw new Error(errors[result.error] ?? "SuperPlane could not check setup. Try again.");
  return result;
}

export function CLIWorkspaceOnboarding() {
  const { requestId = "" } = useParams();
  return <WorkspaceSetup key={requestId} id={requestId} />;
}

function WorkspaceSetup({ id }: { id: string }) {
  const [setup, setSetup] = useState<Setup>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const submit = useCallback(
    async (decision: Decision = {}) => {
      setBusy(true);
      setError("");
      try {
        const result = await advance(id, decision);
        if (result.install_url) {
          window.location.assign(result.install_url);
          return;
        }
        setSetup(result);
        if (decision.repository && result.repository_access_required)
          setError("SuperPlane cannot access this repository. Check GitHub access and try again.");
      } catch (cause) {
        setError(cause instanceof Error ? cause.message : "SuperPlane could not check setup. Try again.");
      } finally {
        setBusy(false);
      }
    },
    [id],
  );
  useEffect(() => {
    void submit();
  }, [submit]);

  if (setup?.status === "ready" || setup?.status === "cancelled") {
    const ready = setup.status === "ready";
    return (
      <FirstRunShell testId={"cli-setup-" + setup.status} visual="preview">
        <FirstRunHeading headline={ready ? "Return to your terminal" : "Setup cancelled"}>
          <p>
            {ready
              ? `Continue setup for ${setup.repository} in the terminal. You can close this tab.`
              : "Run superplane workspace init to start again."}
          </p>
        </FirstRunHeading>
      </FirstRunShell>
    );
  }
  const billing = setup?.repository && !setup.repository_access_required && setup.billing_required;
  return (
    <main className="min-h-dvh bg-background">
      {error || !setup ? (
        <FirstRunShell testId="cli-setup-status" visual="preview">
          <FirstRunHeading headline={error ? "Workspace setup stopped" : "Checking workspace access"}>
            {error && <p role="alert">{error}</p>}
          </FirstRunHeading>
          {error && (
            <Button disabled={busy} onClick={() => void submit()}>
              Try again
            </Button>
          )}
        </FirstRunShell>
      ) : billing ? (
        <PermissionsProvider organizationId={setup.organization_id}>
          <SetupBilling organizationId={setup.organization_id} busy={busy} finish={() => submit()} />
        </PermissionsProvider>
      ) : (
        <SetupGitHub setup={setup} busy={busy} submit={submit} onError={setError} />
      )}
      {setup && (
        <Button
          variant="outline"
          size="sm"
          className="fixed right-5 top-5 z-50"
          disabled={busy}
          onClick={() => void submit({ cancel: true })}
        >
          Cancel setup
        </Button>
      )}
    </main>
  );
}

function SetupBilling({
  organizationId,
  busy,
  finish,
}: {
  organizationId: string;
  busy: boolean;
  finish: () => Promise<void>;
}) {
  const cardStep = useOnboardingCardStep(organizationId);
  if (cardStep.ready && cardStep.available && cardStep.subscriptionNeedsRecovery) {
    return (
      <FirstRunShell testId="cli-setup-billing-recovery" visual="preview" chrome={{ stepIndex: 1, stepCount: 2 }}>
        <FirstRunHeading headline="Fix your subscription">
          <p>Open billing settings in a new tab. Fix your subscription, then return here to check billing.</p>
        </FirstRunHeading>
        <div className="mt-5 flex flex-wrap gap-3">
          <Button asChild>
            <a href={organizationSettingsSectionPath(organizationId, "billing")} target="_blank" rel="noopener">
              Open billing settings
            </a>
          </Button>
          <Button
            variant="outline"
            disabled={busy}
            onClick={async () => {
              await finish();
              void cardStep.refetch();
            }}
          >
            Check billing
          </Button>
        </div>
      </FirstRunShell>
    );
  }
  if (cardStep.ready && !cardStep.available)
    return (
      <FirstRunShell testId="cli-setup-admin" visual="preview">
        <FirstRunHeading headline="Billing setup required">
          <p>Ask an organization admin to complete billing. Then check again.</p>
        </FirstRunHeading>
        <Button disabled={busy} onClick={() => void finish()}>
          Check billing
        </Button>
      </FirstRunShell>
    );
  return (
    <FirstRunCardScreenHost
      organizationId={organizationId}
      flow={{ busy, cardStep, finishSetup: finish }}
      chrome={{ stepIndex: 1, stepCount: 2 }}
    />
  );
}

function SetupGitHub({
  setup,
  busy,
  submit,
  onError,
}: {
  setup: Setup;
  busy: boolean;
  submit: (decision: Decision) => Promise<void>;
  onError: (message: string) => void;
}) {
  const github = useGitHubOnboarding(setup.organization_id);
  const { data } = github;
  const [selected, setSelected] = useState<string | null>(null);
  const connect = async () => {
    const path = window.location.pathname;
    if (data?.providerConfigured) {
      window.location.assign(linkedAccountConnectHref("github", path));
      return;
    }
    try {
      await startPublicGitHubAppCreate(path);
    } catch {
      onError("SuperPlane could not start GitHub App setup. Try again.");
    }
  };
  const ready = Boolean(data?.providerConfigured && (!data.accountConnectionRequired || data.identity));
  useGitHubInstallationChecks(setup.organization_id, ready);
  const names = (data?.repositories ?? []).flatMap((repo) => (repo.fullName ? [repo.fullName] : []));
  const requested = setup.repository;
  const available = names.find((name) => name.toLowerCase() === requested?.toLowerCase());
  useEffect(() => {
    if (available) void submit({ repository: available });
  }, [available, submit]);
  const chrome = { stepIndex: 0, stepCount: setup.billing_required ? 2 : 1 };
  if (github.isError)
    return (
      <FirstRunShell testId="cli-github-error" visual="preview">
        <FirstRunHeading headline="Could not load GitHub access">
          <p>Check your GitHub connection.</p>
        </FirstRunHeading>
        <Button onClick={() => void github.refetch()}>Try again</Button>
      </FirstRunShell>
    );
  if (!ready)
    return (
      <FirstRunConnectScreen
        chrome={chrome}
        loading={github.isPending}
        createApp={!data?.providerConfigured}
        onConnectGitHub={() => void connect()}
      />
    );
  return (
    <>
      {requested && (
        <p className="fixed top-16 left-5 z-40 rounded-md bg-background p-2 text-sm" role="status">
          Grant GitHub access to {requested}.
        </p>
      )}
      <FirstRunChooseScreen
        chrome={chrome}
        repositories={requested ? [] : names}
        selectedRepository={selected}
        githubLogin={data?.identity?.login}
        githubUserId={data?.identity?.userId}
        githubIdentities={data?.identities}
        saving={busy}
        switchingGitHubAccount={github.selectIdentity?.isPending}
        pendingOrganizations={data?.pendingRequests?.map((request) => request.accountLogin ?? "")}
        synchronizing={data?.synchronizing}
        onSelectRepository={setSelected}
        onClearRepository={() => setSelected(null)}
        onSelectGitHubIdentity={(userId) => {
          setSelected(null);
          github.selectIdentity.mutate(userId, {
            onError: () => onError("SuperPlane could not switch GitHub accounts. Try again."),
          });
        }}
        onConnectAnotherGitHubAccount={() => void connect()}
        onGrantAccess={() => void submit({ install: true })}
        onContinue={() => {
          if (selected) void submit({ repository: selected });
        }}
      />
    </>
  );
}
