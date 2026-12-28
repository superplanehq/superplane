import { Button } from "@/components/ui/button";
import { useAccountOrganizations } from "@/hooks/useAccountOrganizations";
import { useAvailableIntegrations, useConnectedIntegrations, useCreateIntegration } from "@/hooks/useIntegrations";
import { organizationMatchesRoute, organizationRouteId } from "@/lib/accountOrganizations";
import { getApiErrorMessage } from "@/lib/errors";
import { integrationNameSet } from "@/lib/integrationCatalog";
import { usesSlackOAuth } from "@/lib/integrations";
import { slackOAuthError, startSlackOAuth } from "@/lib/slackOAuth";
import { useState } from "react";
import { Link, useLocation } from "react-router";

function slackInstallPath(organization: string) {
  return `/slack/install?organization=${encodeURIComponent(organization)}`;
}

export function SlackInstall() {
  const organizations = useAccountOrganizations();
  const { search } = useLocation();
  if (organizations.isLoading) {
    return <p className="m-8 text-sm text-muted-foreground">Loading organizations…</p>;
  }
  if (organizations.isError) {
    return (
      <p role="alert" className="m-8 text-sm text-destructive">
        SuperPlane could not load your organizations. Refresh the page and try again.
      </p>
    );
  }
  const available = organizations.data ?? [];
  const requested = new URLSearchParams(search).get("organization");
  const selected = requested
    ? available.find((organization) => organizationMatchesRoute(organization, requested))
    : available.length === 1
      ? available[0]
      : undefined;

  return (
    <main className="mx-auto flex w-full max-w-md flex-col gap-4 px-6 py-12">
      <h1 className="text-xl font-semibold">Connect Slack</h1>
      {selected ? (
        <SlackInstallConnection key={selected.id} organization={organizationRouteId(selected)} name={selected.name} />
      ) : available.length ? (
        <>
          <p className="text-sm text-muted-foreground">Select the SuperPlane organization for this Slack connection.</p>
          {available.map((organization) => (
            <Button key={organization.id} variant="outline" asChild>
              <Link to={slackInstallPath(organizationRouteId(organization))}>{organization.name}</Link>
            </Button>
          ))}
        </>
      ) : (
        <>
          <p className="text-sm text-muted-foreground">
            Create an organization, then return to this page to connect Slack.
          </p>
          <Button asChild>
            <Link to="/onboarding">Create an organization</Link>
          </Button>
        </>
      )}
    </main>
  );
}

function SlackInstallConnection({ organization, name }: { organization: string; name: string }) {
  const { search } = useLocation();
  const definitions = useAvailableIntegrations({ organizationId: organization });
  const connected = useConnectedIntegrations(organization);
  const create = useCreateIntegration(organization, "install_wizard");
  const [error, setError] = useState<string | undefined>(slackOAuthError(search));
  const readyId = new URLSearchParams(search).get("slackIntegrationId");
  const ready = connected.data?.find(
    (item) =>
      item.metadata?.id === readyId && item.metadata?.integrationName === "slack" && item.status?.state === "ready",
  );
  const canConnect = usesSlackOAuth(definitions.data?.find((item) => item.name === "slack"));
  const connect = async () => {
    setError(undefined);
    try {
      await startSlackOAuth({
        returnTo: slackInstallPath(organization),
        existingNames: integrationNameSet(connected.data ?? []),
        create: async (payload) => (await create.mutateAsync(payload)).data,
      });
    } catch (cause) {
      setError(getApiErrorMessage(cause, "SuperPlane could not connect to Slack. Try again."));
    }
  };

  if (ready) {
    return (
      <>
        <p role="status">Slack is connected to {name}.</p>
        <Button asChild>
          <Link to={`/${organization}`}>Open {name}</Link>
        </Button>
      </>
    );
  }
  return (
    <>
      <p className="text-sm text-muted-foreground">Connect a Slack workspace to {name}.</p>
      {error ? (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      ) : null}
      <Button disabled={!canConnect || create.isPending} onClick={() => void connect()}>
        Connect Slack
      </Button>
      {!definitions.isLoading && !canConnect ? (
        <p className="text-sm text-muted-foreground">Slack authorization is unavailable on this instance.</p>
      ) : null}
    </>
  );
}
