import { useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router";
import type { MeDescribeVcsProviderOnboardingResponse } from "@/api-client";
import { Button } from "@/components/ui/button";
import { useConnectedIntegrations, useCreateIntegration } from "@/hooks/useIntegrations";
import { useOrganization } from "@/hooks/useOrganizationData";
import { linkedAccountConnectHref } from "@/lib/accountSettings";
import { githubHostFromIntegration } from "@/lib/githubHost";
import { cliWorkspaceSetupReturnPath } from "@/lib/integrationSetupReturn";
import { organizationIntegrationsPath } from "@/lib/integrationSettingsPaths";
import { connectPrivateGitHubApp } from "@/lib/privateGitHubApp";
import { GitHubAppInstallationLink } from "@/pages/organization/settings/GitHubAppInstallationLink";
import { CLIGitHub } from "./CLIGitHub";
import { FirstRunHeading, FirstRunShell } from "./first-run/FirstRunShell";
import { sphereFor } from "./first-run/firstRunSphereFor";
import { bitbucketInstallationAttemptMs } from "./bitbucketOnboardingPoll";
import { useBitbucketOnboarding } from "./useBitbucketOnboarding";
import { installedSlugs } from "./useFirstRunBitbucket";
import { navigateGitHubWindow, openGitHubWindow } from "./useFirstRunGitHub";

export function CLIBitbucketAccess({
  organizationId,
  repository,
  accessRequired,
  billing,
  busy,
  manageAccess,
  onBack,
  onRepository,
  onContinue,
}: {
  organizationId: string;
  repository?: string;
  accessRequired: boolean;
  billing: boolean;
  busy: boolean;
  manageAccess: boolean;
  onBack?: () => void;
  onRepository: (name: string) => void;
  onContinue: () => void;
}) {
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState<{ knownSlugs: string[] } | null>(null);
  const popupRef = useRef<Window | null>(null);
  const bitbucket = useBitbucketOnboarding(organizationId, { attemptActive: attempt !== null });
  const { data: organization } = useOrganization(organizationId);
  const { connected, available, canContinue, autoContinue } = bitbucketRepositoryAccess(
    bitbucket.data,
    repository,
    accessRequired,
    manageAccess,
  );
  const slugs = installedSlugs(bitbucket.data).join(",");
  const refetchOnboarding = bitbucket.refetch;
  useEffect(() => {
    if (!attempt) return;
    const newWorkspace = slugs.split(",").some((slug) => slug && !attempt.knownSlugs.includes(slug));
    if (available || (!repository && newWorkspace)) setAttempt(null);
  }, [attempt, available, repository, slugs]);
  useEffect(() => {
    if (!attempt) return;
    const timeout = setTimeout(() => setAttempt(null), bitbucketInstallationAttemptMs);
    const watch = setInterval(() => {
      if (!popupRef.current?.closed) return;
      popupRef.current = null;
      clearInterval(watch);
      // The repository catalog can update after the installation window closes.
      void refetchOnboarding();
    }, 1_000);
    return () => {
      clearTimeout(timeout);
      clearInterval(watch);
    };
  }, [attempt, refetchOnboarding]);
  const submittedRepository = useRef("");
  useEffect(() => {
    if (busy || bitbucket.isError) return;
    // Submit a selected repository once; a link with grant=1 must not resubmit it.
    if (available) {
      if (submittedRepository.current === available) return;
      submittedRepository.current = available;
      onRepository(available);
    } else if (autoContinue) onContinue();
  }, [available, autoContinue, bitbucket.isError, busy, onContinue, onRepository]);

  if (bitbucket.isError || !bitbucket.data?.providerConfigured || available || autoContinue) {
    return (
      <BitbucketStatus
        onBack={onBack}
        checking={bitbucket.isPending || Boolean(available) || autoContinue}
        retry={bitbucket.isError ? () => void bitbucket.refetch() : undefined}
      />
    );
  }

  const connect = () =>
    window.location.assign(linkedAccountConnectHref("bitbucket", cliWorkspaceSetupReturnPath(manageAccess)));
  const grant = async () => {
    const popup = openGitHubWindow();
    popupRef.current = popup;
    setError("");
    try {
      const url = await bitbucket.startInstallation.mutateAsync();
      setAttempt({ knownSlugs: slugs.split(",").filter(Boolean) });
      navigateGitHubWindow(popup, url);
    } catch {
      popup?.close();
      setError("SuperPlane could not open Bitbucket installation. Try again.");
    }
  };
  return (
    <CLIGitHub
      provider="bitbucket"
      data={bitbucket.data}
      requested={repository}
      organization={organization?.metadata?.name}
      connected={connected}
      busy={busy || bitbucket.startInstallation.isPending || bitbucket.selectIdentity.isPending}
      billing={billing}
      message={error}
      onBack={onBack}
      onConnect={connect}
      onSwitch={(id) =>
        bitbucket.selectIdentity.mutate(id, {
          onError: () => setError("SuperPlane could not switch Bitbucket accounts. Try again."),
        })
      }
      onGrant={() => void grant()}
      onContinue={canContinue ? onContinue : undefined}
    />
  );
}

function bitbucketRepositoryAccess(
  data: MeDescribeVcsProviderOnboardingResponse | undefined,
  repository: string | undefined,
  accessRequired: boolean,
  manageAccess: boolean,
) {
  const connected = Boolean(data?.identity);
  const names = (data?.repositories ?? []).flatMap((entry) => (entry.fullName ? [entry.fullName] : []));
  const requested = repository?.toLowerCase();
  const available = names.find((name) => name.toLowerCase() === requested);
  const canContinue = !repository && (!accessRequired || (connected && names.length > 0));
  return { connected, available, canContinue, autoContinue: canContinue && !manageAccess };
}

function BitbucketStatus({ checking, retry, onBack }: { checking: boolean; retry?: () => void; onBack?: () => void }) {
  return (
    <FirstRunShell
      testId="cli-bitbucket-status"
      visual="preview"
      chrome={{ stepIndex: 0, stepCount: 1, onBack }}
      sphere={sphereFor("connect", null)}
    >
      <FirstRunHeading headline="Connect Bitbucket">
        {retry ? (
          <p role="alert">SuperPlane could not check Bitbucket access.</p>
        ) : checking ? (
          <p role="status">Checking repository access.</p>
        ) : (
          <p>Ask an installation admin to configure the Bitbucket app.</p>
        )}
      </FirstRunHeading>
      {retry && (
        <Button className="mt-5" onClick={retry}>
          Try again
        </Button>
      )}
    </FirstRunShell>
  );
}

export function CLIEnterpriseAccess({
  organizationId,
  host,
  accessRequired,
  manageAccess,
  busy,
  onBack,
  onContinue,
}: {
  organizationId: string;
  host: string;
  accessRequired: boolean;
  manageAccess: boolean;
  busy: boolean;
  onBack?: () => void;
  onContinue: () => void;
}) {
  const navigate = useNavigate();
  const create = useCreateIntegration(organizationId, "install_wizard");
  const { data: connected = [], isPending } = useConnectedIntegrations(organizationId);
  const [error, setError] = useState("");
  const showGrants = accessRequired || manageAccess;
  const installations = connected.filter(
    (integration) =>
      integration.status?.state === "ready" &&
      githubHostFromIntegration(integration).toLowerCase() === host &&
      integration.status.properties?.some(({ name, value }) => name === "appInstallationURL" && value),
  );
  const connect = async () => {
    setError("");
    try {
      await connectPrivateGitHubApp({
        useWizard: true,
        organizationId,
        host,
        returnTo: cliWorkspaceSetupReturnPath(manageAccess),
        integrationsBasePath: organizationIntegrationsPath(organizationId),
        existingNames: new Set(connected.flatMap((item) => (item.metadata?.name ? [item.metadata.name] : []))),
        connected,
        goTo: navigate,
        create: async (payload) => (await create.mutateAsync(payload)).data,
      });
    } catch {
      setError("SuperPlane could not open GitHub Enterprise setup. Try again.");
    }
  };
  return (
    <FirstRunShell
      testId="cli-enterprise-access"
      visual="preview"
      chrome={{ stepIndex: 0, stepCount: 1, onBack }}
      busy={busy || create.isPending}
      sphere={sphereFor("connect", null)}
    >
      <FirstRunHeading headline="Connect GitHub Enterprise Cloud">
        <p>{host}</p>
        {error && <p role="alert">{error}</p>}
      </FirstRunHeading>
      <div className="mt-8 space-y-4">
        {showGrants && installations.length > 0 && (
          <>
            <p>Open a GitHub App to change repository access. Then return here to continue.</p>
            {installations.map((integration) => (
              <div key={integration.metadata?.id} className="flex items-center justify-between gap-3">
                {integration.metadata?.name}
                <GitHubAppInstallationLink integration={integration} />
              </div>
            ))}
          </>
        )}
        {showGrants && (
          <Button className="w-full" disabled={busy || isPending || create.isPending} onClick={() => void connect()}>
            {installations.length ? "Connect another GitHub App" : "Set up GitHub Enterprise"}
          </Button>
        )}
        {(!accessRequired || installations.length > 0) && (
          <Button className="w-full" disabled={busy || create.isPending} onClick={onContinue}>
            {accessRequired ? "Check access" : "Continue in terminal"}
          </Button>
        )}
      </div>
    </FirstRunShell>
  );
}
