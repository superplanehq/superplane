import { useCallback, useEffect, useState } from "react";
import { useParams } from "react-router";
import { Button } from "@/components/ui/button";
import { PermissionsProvider } from "@/contexts/PermissionsProvider";
import { linkedAccountConnectHref } from "@/lib/accountSettings";
import { startPublicGitHubAppCreate } from "@/lib/githubAppManifest";
import { cliWorkspaceSetupReturnPath } from "@/lib/integrationSetupReturn";
import { useConsumeIntegrationSetupReturnOnArrival } from "@/hooks/useConsumeIntegrationSetupReturnOnArrival";
import { organizationSettingsSectionPath } from "../../lib/factoryPagePaths";
import { FirstRunCardScreenHost } from "./FirstRunCardScreenHost";
import { useOrganization } from "@/hooks/useOrganizationData";
import { useBillingProductEnabled } from "@/hooks/useBillingProductEnabled";
import { FirstRunHeading, FirstRunShell } from "./first-run/FirstRunShell";
import { sphereFor, repositorySphereFor } from "./first-run/firstRunSphereFor";
import { CLIGitHub } from "./CLIGitHub";
import { CLIConnectAgent } from "./CLIConnectAgent";
import { CLIBitbucketAccess, CLIEnterpriseAccess } from "./CLIRepositoryProviders";
import { FirstRunGitHubEnterpriseHostScreen } from "./first-run/FirstRunGitHubEnterpriseHostScreen";
import { FirstRunHostScreen } from "./first-run/FirstRunHostScreen";
import { FEATURE_GITHUB_ENTERPRISE, hasOrganizationEnterpriseFeature } from "@/lib/license";
import { useGitHubInstallationChecks, useGitHubOnboarding } from "./useGitHubOnboarding";
import { useOnboardingCardStep } from "./useOnboardingCardStep";

type Setup = {
  status: "pending" | "ready" | "cancelled" | "expired";
  organization_id: string;
  repository?: string;
  repository_host?: string;
  repository_access_required: boolean;
  billing_required: boolean;
  model_sources?: {
    browser_setup_required?: boolean;
    connectable?: { id: string; display_name?: string }[];
  };
  install_url?: string;
};
type Decision = {
  continue_in_terminal?: boolean;
  repository?: string;
  repository_host?: string;
  cancel?: boolean;
  install?: boolean;
};

const errors: Record<string, string> = {
  request_unavailable: "Open the latest setup link with the account you used in the terminal.",
  sign_in_required: "Sign in again with superplane auth login.",
  organization_unavailable: "You no longer have access to this organization.",
  organization_suspended: "This organization is suspended. Contact your organization admin.",
  sso_required: "Sign in with your organization’s SSO provider and run superplane auth login again.",
  permission_denied: "Ask your organization admin for permission to create and update workspaces.",
  installation_unavailable: "SuperPlane could not start GitHub App installation. Check the GitHub App settings.",
  invalid_repository_host: "Select a supported Git provider.",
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
  if (!response.ok && (result.error === "expired" || result.error === "cancelled"))
    return { ...result, status: result.error };
  if (!response.ok) throw new Error(errors[result.error] ?? "SuperPlane could not check setup. Try again.");
  return result;
}

export function CLIWorkspaceOnboarding() {
  const { requestId = "" } = useParams();
  return <WorkspaceSetup key={requestId} id={requestId} />;
}

type ProviderScreen = "providers" | "enterprise-host" | null;

function isAgentPending(result: Setup): boolean {
  return (
    result.status === "pending" &&
    Boolean(result.repository) &&
    !result.repository_access_required &&
    !result.billing_required &&
    Boolean(result.model_sources?.browser_setup_required)
  );
}

function setupScreen(setup: Setup | undefined, providerScreen: ProviderScreen) {
  if (!setup) return null;
  if (!setup.repository && !setup.repository_host) return providerScreen ?? "providers";
  if (setup.repository_access_required) return providerScreen;
  // A selected repository with pending billing proceeds even if the link asked to manage access.
  if (setup.billing_required) return "billing";
  // Repository-free access checks hand selection back to the terminal first.
  if (setup.repository && setup.model_sources?.browser_setup_required) return "agent";
  return providerScreen;
}

function useWorkspaceSetup(id: string) {
  const [setup, setSetup] = useState<Setup>();
  const [providerScreen, setProviderScreen] = useState<ProviderScreen>(null);
  const [managingAccess, setManagingAccess] = useState(
    () => new URLSearchParams(window.location.search).get("grant") === "1",
  );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [agentNotice, setAgentNotice] = useState("");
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
        setAgentNotice(
          decision.continue_in_terminal && isAgentPending(result)
            ? "No model source is ready yet. Connect one, then check the connection again."
            : "",
        );
        if (decision.repository_host) setProviderScreen(null);
        if (decision.continue_in_terminal) setManagingAccess(false);
        if ((decision.repository || decision.continue_in_terminal) && result.repository_access_required)
          setError("SuperPlane cannot access this repository. Check access with your Git provider and try again.");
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

  const screen = setupScreen(setup, providerScreen);
  return { setup, screen, managingAccess, busy, error, agentNotice, submit, setError, setProviderScreen };
}

function WorkspaceSetup({ id }: { id: string }) {
  const { setup, screen, managingAccess, busy, error, agentNotice, submit, setError, setProviderScreen } =
    useWorkspaceSetup(id);
  const [billingBusy, setBillingBusy] = useState(false);
  const continueInTerminal = useCallback(() => submit({ continue_in_terminal: true }), [submit]);
  const pending = setup?.status === "pending";
  const backToProviders = setup?.repository ? undefined : () => setProviderScreen("providers");
  const host = setup?.repository_host || "github.com";
  const enterprise = useOrganization(setup?.organization_id ?? "", host.endsWith(".ghe.com"));
  // The provider can return directly to this page, bypassing the organization routes.
  useConsumeIntegrationSetupReturnOnArrival(enterprise.data?.metadata?.slug);
  return (
    <main>
      {error ? (
        <CLIStatus title="Workspace setup stopped" message={error} retry={() => void submit()} busy={busy} />
      ) : !setup ? (
        <CLIStatus title="Checking workspace access" />
      ) : !pending ? (
        <CLISetupResult status={setup.status} repository={setup.repository} />
      ) : screen === "billing" ? (
        <PermissionsProvider organizationId={setup.organization_id}>
          <SetupBilling
            organizationId={setup.organization_id}
            repository={setup.repository}
            busy={busy}
            finish={continueInTerminal}
            onBusyChange={setBillingBusy}
          />
        </PermissionsProvider>
      ) : screen === "agent" ? (
        <PermissionsProvider organizationId={setup.organization_id}>
          <CLIConnectAgent
            organizationId={setup.organization_id}
            repository={setup.repository}
            connectable={setup.model_sources?.connectable}
            busy={busy}
            checkConnection={continueInTerminal}
            notice={agentNotice}
          />
        </PermissionsProvider>
      ) : screen === "providers" ? (
        <CLIProviderPicker
          organizationId={setup.organization_id}
          host={setup.repository_host}
          busy={busy}
          onGitHub={() => void submit({ repository_host: "github.com" })}
          onBitbucket={() => void submit({ repository_host: "bitbucket.org" })}
          onEnterprise={() => setProviderScreen("enterprise-host")}
        />
      ) : screen === "enterprise-host" ? (
        <FirstRunGitHubEnterpriseHostScreen
          initialHost={host.endsWith(".ghe.com") ? host : ""}
          connecting={busy}
          chrome={{ stepIndex: 0, stepCount: 1, onBack: () => setProviderScreen("providers") }}
          sphere={sphereFor("connect", null)}
          onContinueHost={(name) => void submit({ repository_host: name })}
          onContinueOrganization={() => undefined}
        />
      ) : host === "bitbucket.org" ? (
        <CLIBitbucketAccess
          organizationId={setup.organization_id}
          repository={setup.repository}
          accessRequired={setup.repository_access_required}
          billing={setup.billing_required}
          busy={busy}
          manageAccess={managingAccess}
          onBack={backToProviders}
          onRepository={(repository) => void submit({ repository })}
          onContinue={continueInTerminal}
        />
      ) : host !== "github.com" ? (
        <CLIEnterpriseAccess
          organizationId={enterprise.data?.metadata?.slug ?? (enterprise.isLoading ? "" : setup.organization_id)}
          host={host}
          accessRequired={setup.repository_access_required}
          manageAccess={managingAccess}
          onBack={backToProviders}
          onContinue={continueInTerminal}
          busy={busy}
        />
      ) : (
        <SetupGitHub
          managingAccess={managingAccess}
          setup={setup}
          busy={busy}
          submit={submit}
          onError={setError}
          onBack={backToProviders}
        />
      )}
      {pending && (
        <Button
          variant="outline"
          size="sm"
          className="fixed right-5 top-5 z-50"
          disabled={busy || billingBusy}
          onClick={() => void submit({ cancel: true })}
        >
          Cancel setup
        </Button>
      )}
    </main>
  );
}

function CLIProviderPicker({
  organizationId,
  host,
  busy,
  onGitHub,
  onBitbucket,
  onEnterprise,
}: {
  organizationId: string;
  host?: string;
  busy: boolean;
  onGitHub: () => void;
  onBitbucket: () => void;
  onEnterprise: () => void;
}) {
  const { data: organization, isLoading } = useOrganization(organizationId);
  const billingEnabled = useBillingProductEnabled();
  const licensed = hasOrganizationEnterpriseFeature(organization, FEATURE_GITHUB_ENTERPRISE);
  return (
    <FirstRunHostScreen
      selectedHost={host === "bitbucket.org" ? "bitbucket" : host === "github.com" ? "github" : null}
      githubEnterpriseSelected={host?.endsWith(".ghe.com")}
      githubEnterpriseLicensed={licensed}
      hideGitHubEnterprise={billingEnabled && !licensed}
      loading={isLoading || busy}
      chrome={{ stepIndex: 0, stepCount: 1 }}
      sphere={sphereFor("connect", null)}
      onChooseHost={(provider) => {
        if (provider === "github") onGitHub();
        if (provider === "bitbucket") onBitbucket();
        if (provider === "github-enterprise") onEnterprise();
      }}
    />
  );
}

function CLIStatus({
  title,
  message,
  testId = "cli-setup-status",
  retry,
  busy,
  repository,
}: {
  title: string;
  message?: string;
  testId?: string;
  retry?: () => void;
  busy?: boolean;
  repository?: string;
}) {
  return (
    <FirstRunShell
      testId={testId}
      visual="preview"
      sphere={repository ? repositorySphereFor(repository) : sphereFor("connect", null)}
    >
      <FirstRunHeading headline={title}>
        {message && (
          <p role={retry ? "alert" : "status"} className="[overflow-wrap:anywhere]">
            {message}
          </p>
        )}
      </FirstRunHeading>
      {retry && (
        <Button className="mt-5" disabled={busy} onClick={retry}>
          Try again
        </Button>
      )}
    </FirstRunShell>
  );
}

function CLISetupResult({ status, repository }: Pick<Setup, "status" | "repository">) {
  if (status === "ready")
    return (
      <CLIStatus
        testId="cli-setup-ready"
        title="Setup complete"
        repository={repository}
        message={
          repository
            ? `SuperPlane can access ${repository}. Return to your terminal. If the command stopped, run it again.`
            : "Return to your terminal to choose a repository."
        }
      />
    );
  return (
    <CLIStatus
      testId={"cli-setup-" + status}
      title={status === "expired" ? "Setup link expired" : "Setup cancelled"}
      message="Run superplane workspace init again to start a new setup."
    />
  );
}

function SetupBilling({
  organizationId,
  repository,
  onBusyChange,
  busy,
  finish,
}: {
  organizationId: string;
  repository?: string;
  onBusyChange: (busy: boolean) => void;
  busy: boolean;
  finish: () => Promise<void>;
}) {
  const cardStep = useOnboardingCardStep(organizationId);
  if (cardStep.ready && cardStep.available && cardStep.subscriptionNeedsRecovery) {
    return (
      <FirstRunShell
        testId="cli-setup-billing-recovery"
        visual="preview"
        sphere={repositorySphereFor(repository)}
        chrome={{ stepIndex: 1, stepCount: 2 }}
      >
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
      <FirstRunShell testId="cli-setup-admin" visual="preview" sphere={repositorySphereFor(repository)}>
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
      sphere={repositorySphereFor(repository)}
      onBusyChange={onBusyChange}
      organizationId={organizationId}
      flow={{ busy, cardStep, finishSetup: finish }}
      chrome={{ stepIndex: 1, stepCount: 2 }}
    />
  );
}

function SetupGitHub({
  managingAccess,
  setup,
  busy,
  submit,
  onError,
  onBack,
}: {
  managingAccess: boolean;
  setup: Setup;
  busy: boolean;
  submit: (decision: Decision) => Promise<void>;
  onError: (message: string) => void;
  onBack?: () => void;
}) {
  const github = useGitHubOnboarding(setup.organization_id);
  const { data } = github;
  const { data: organization } = useOrganization(setup.organization_id);
  const connect = async () => {
    const path = cliWorkspaceSetupReturnPath(managingAccess);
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
  const { ready, available, canReturn, autoReturn } = githubAccessState(data, setup, managingAccess);
  useGitHubInstallationChecks(setup.organization_id, ready);
  const requested = setup.repository;
  useEffect(() => {
    if (available) {
      void submit({ repository: available });
      return;
    }
    if (autoReturn) void submit({ continue_in_terminal: true });
  }, [available, autoReturn, submit]);
  if (github.isError)
    return (
      <CLIStatus
        title="Could not load GitHub access"
        message="Check your GitHub connection."
        retry={() => void github.refetch()}
      />
    );
  if (!data || github.isPending || available || autoReturn) return <CLIStatus title="Checking workspace access" />;
  return (
    <CLIGitHub
      data={data}
      requested={requested}
      connected={ready}
      organization={organization?.metadata?.name}
      busy={busy || github.selectIdentity?.isPending}
      billing={setup.billing_required}
      onBack={onBack}
      onConnect={connect}
      onSwitch={(userId) =>
        github.selectIdentity.mutate(userId, {
          onError: () => onError("SuperPlane could not switch GitHub accounts. Try again."),
        })
      }
      onGrant={() => void submit({ install: true })}
      onContinue={canReturn ? () => void submit({ continue_in_terminal: true }) : undefined}
    />
  );
}

function githubAccessState(
  data: ReturnType<typeof useGitHubOnboarding>["data"],
  setup: Setup,
  managingAccess: boolean,
) {
  const ready = Boolean(data?.providerConfigured && (!data.accountConnectionRequired || data.identity));
  const names = (data?.repositories ?? []).flatMap((repo) => (repo.fullName ? [repo.fullName] : []));
  const requested = setup.repository;
  const available = names.find((name) => name.toLowerCase() === requested?.toLowerCase());
  const canReturn = !requested && (!setup.repository_access_required || (ready && names.length > 0));
  return { ready, available, canReturn, autoReturn: canReturn && !managingAccess };
}
