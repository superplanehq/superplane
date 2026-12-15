import { Button } from "@/components/ui/button";
import { linkedAccountConnectHref } from "@/lib/accountSettings";
import { startPublicGitHubAppCreate } from "@/lib/githubAppManifest";
import { useState } from "react";
import { useLocation, useSearchParams } from "react-router";

import { navigateGitHubWindow, openGitHubWindow } from "./useFirstRunGitHub";
import { useGitHubOnboarding } from "./useGitHubOnboarding";

export function WorkspaceInitGitHubPage() {
  const location = useLocation();
  const [params] = useSearchParams();
  const organizationId = params.get("organizationId") ?? "";
  const callback = params.get("callback");
  const state = params.get("state");
  const returnPath = `${location.pathname}${location.search}`;
  const onboarding = useGitHubOnboarding(organizationId, { workspaceInit: true });

  return (
    <main className="mx-auto w-full max-w-xl space-y-6 px-6 py-12">
      <header className="space-y-2">
        <h1 className="workspace-page-title font-semibold">GitHub access for workspace setup</h1>
        <p className="text-sm text-muted-foreground">
          Connect GitHub and give the SuperPlane GitHub App access to the repository. Then return to your terminal.
        </p>
      </header>

      {callback && state && <WorkspaceInitAuthorization callback={callback} state={state} />}

      {onboarding.isPending && (
        <p role="status" className="text-sm">
          Loading GitHub access…
        </p>
      )}
      {onboarding.isError && (
        <div className="space-y-2">
          <p role="alert" className="text-sm text-destructive">
            SuperPlane could not load GitHub access.
          </p>
          <Button variant="outline" onClick={() => void onboarding.refetch()}>
            Retry
          </Button>
        </div>
      )}

      <WorkspaceInitGitHubControls onboarding={onboarding} organizationId={organizationId} returnPath={returnPath} />
    </main>
  );
}

function WorkspaceInitGitHubControls({
  onboarding,
  organizationId,
  returnPath,
}: {
  onboarding: ReturnType<typeof useGitHubOnboarding>;
  organizationId: string;
  returnPath: string;
}) {
  const [error, setError] = useState("");
  const github = onboarding.data;
  if (!github) return null;

  return (
    <section className="space-y-4">
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      <WorkspaceInitGitHubIdentity onboarding={onboarding} returnPath={returnPath} reportError={setError} />
      {!github.providerConfigured && organizationId && (
        <Button
          variant="outline"
          onClick={() =>
            void startPublicGitHubAppCreate(returnPath).catch(() =>
              setError("SuperPlane could not open GitHub App setup. Try again."),
            )
          }
        >
          Create GitHub App
        </Button>
      )}
      {github.providerConfigured && (!github.accountConnectionRequired || github.identity) && (
        <WorkspaceInitInstallationActions onboarding={onboarding} reportError={setError} />
      )}
      {Boolean(github.pendingRequests?.length) && (
        <p role="status" className="text-sm">
          A GitHub organization owner must approve your installation request. The CLI updates when access is available.
        </p>
      )}
      {github.synchronizing && (
        <p role="status" className="text-sm">
          Updating repository access…
        </p>
      )}
    </section>
  );
}

function WorkspaceInitGitHubIdentity({
  onboarding,
  returnPath,
  reportError,
}: {
  onboarding: ReturnType<typeof useGitHubOnboarding>;
  returnPath: string;
  reportError: (message: string) => void;
}) {
  const github = onboarding.data;
  if (!github?.accountConnectionRequired && !github?.identity) return null;
  const identity = github.identity;
  const otherIdentities = (github.identities ?? []).filter(
    (other) => other.userId && other.userId !== identity?.userId,
  );

  return (
    <>
      {identity?.login && (
        <p className="text-sm">
          Connected to GitHub as <strong>{identity.login}</strong>.
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        <Button asChild variant={identity ? "outline" : "default"}>
          <a href={linkedAccountConnectHref("github", returnPath)}>
            {identity ? "Connect another GitHub account" : "Connect GitHub"}
          </a>
        </Button>
        {otherIdentities.map((other) => (
          <Button
            key={other.userId}
            variant="outline"
            disabled={onboarding.selectIdentity.isPending}
            onClick={() =>
              onboarding.selectIdentity.mutate(other.userId!, {
                onError: () => reportError("SuperPlane could not switch GitHub accounts. Try again."),
              })
            }
          >
            Use {other.login}
          </Button>
        ))}
      </div>
    </>
  );
}

function WorkspaceInitInstallationActions({
  onboarding,
  reportError,
}: {
  onboarding: ReturnType<typeof useGitHubOnboarding>;
  reportError: (message: string) => void;
}) {
  const installations = new Map(
    onboarding.data?.repositories?.flatMap((repo) =>
      repo.installationId ? [[repo.installationId, repo.accountLogin || repo.fullName || "GitHub"] as const] : [],
    ),
  );

  async function openSettings(getUrl: () => Promise<string>) {
    reportError("");
    const popup = openGitHubWindow();
    try {
      navigateGitHubWindow(popup, await getUrl());
    } catch {
      popup?.close();
      reportError("SuperPlane could not open GitHub settings. Try again.");
    }
  }

  return (
    <div className="flex flex-wrap gap-2">
      <Button
        variant="outline"
        disabled={onboarding.startInstallation.isPending}
        onClick={() => void openSettings(() => onboarding.startInstallation.mutateAsync())}
      >
        Grant repository access
      </Button>
      {Array.from(installations, ([id, owner]) => (
        <Button
          key={id}
          variant="outline"
          disabled={onboarding.configureInstallation.isPending}
          onClick={() => void openSettings(() => onboarding.configureInstallation.mutateAsync(id))}
        >
          Change repository access for {owner}
        </Button>
      ))}
    </div>
  );
}

function WorkspaceInitAuthorization({ callback, state }: { callback: string; state: string }) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function authorizeCLI() {
    setError("");
    setBusy(true);
    try {
      const response = await fetch("/api/v1/workspace-init/session", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ callback, state }),
      });
      if (!response.ok) {
        setError((await response.text()).trim());
        return;
      }
      const { redirect } = (await response.json()) as { redirect: string };
      window.location.replace(redirect);
    } catch {
      setError("SuperPlane could not authorize the CLI. Try again.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="space-y-3 rounded-md border p-4">
      <h2 className="font-medium">Connect the SuperPlane CLI</h2>
      <p className="text-sm text-muted-foreground">
        Authorize workspace setup and let the CLI save a personal token when it creates your organization.
      </p>
      <Button disabled={busy} onClick={() => void authorizeCLI()}>
        Authorize CLI
      </Button>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
    </section>
  );
}
