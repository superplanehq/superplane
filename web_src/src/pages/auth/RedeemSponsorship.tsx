import { useId, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  organizationsPreviewSponsorship,
  organizationsRedeemSponsorship,
  type OrganizationsPreviewSponsorshipResponse,
} from "@/api-client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { LoadingButton } from "@/components/ui/loading-button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { accountOrganizationsQueryKey } from "@/hooks/useAccountOrganizations";
import { usePageTitle } from "@/hooks/usePageTitle";
import { parseAccountOrganizations, organizationRouteId, type AccountOrganization } from "@/lib/accountOrganizations";
import { getApiErrorMessage, getResponseErrorMessage } from "@/lib/errors";
import { centsToDollarInput } from "@/lib/hostedCredit";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { LoginLayout } from "./LoginLayout";

const tokenKey = "superplaneSponsorshipToken";

function readToken() {
  try {
    return sessionStorage.getItem(tokenKey) ?? undefined;
  } catch {
    return undefined;
  }
}

export function RedeemSponsorship() {
  usePageTitle(["Sponsorship"]);
  const [token] = useState(readToken);
  // Keep the secret out of query keys and never reuse a previous link's offer.
  const pageId = useId();
  const preview = useQuery({
    queryKey: ["sponsorship", pageId],
    queryFn: async () => (await organizationsPreviewSponsorship({ body: { token } })).data,
    enabled: Boolean(token),
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });

  if (!token) {
    return (
      <LoginLayout
        heading="Open the sponsorship link"
        subheading="Enable browser storage. Open the original link in the browser where you signed in."
      />
    );
  }
  if (preview.isPending) return <LoginLayout heading="Sponsorship" subheading="Loading your sponsorship…" />;
  if (
    !preview.data?.planName ||
    !preview.data.months ||
    !(Number(preview.data.creditAmountCents) > 0) ||
    preview.isError
  ) {
    return (
      <LoginLayout heading="Sponsorship unavailable" subheading="Check the link or ask for a new one.">
        <p role="alert" className="text-sm text-destructive">
          {getApiErrorMessage(preview.error, "SuperPlane could not load this sponsorship.")}
        </p>
        <Button className="mt-4 w-full" onClick={() => preview.refetch()} disabled={preview.isFetching}>
          Try again
        </Button>
      </LoginLayout>
    );
  }
  return <SponsorshipForm offer={preview.data} token={token} />;
}

function SponsorshipTerms({ offer }: { offer: OrganizationsPreviewSponsorshipResponse }) {
  return (
    <div className="space-y-2 border-b border-border pb-4">
      <h2 className="wrap-anywhere font-medium">{offer.planName}</h2>
      <p className="text-sm">
        ${centsToDollarInput(Number(offer.creditAmountCents))} in monthly credits for {offer.months}{" "}
        {offer.months === 1 ? "month" : "months"}.
      </p>
      <p className="text-sm text-muted-foreground">
        Unused sponsorship credits expire each month. Plan changes can affect the next amount. Your organization keeps
        the plan when the sponsorship ends.
      </p>
    </div>
  );
}

async function createOrganization(name: string): Promise<AccountOrganization> {
  const response = await fetch("/organizations", {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name }),
  });
  const fallback = "SuperPlane could not create the organization. Try again.";
  if (!response.ok) throw new Error(await getResponseErrorMessage(response, fallback));
  const { id, slug } = await response.json();
  if (!id || !slug) throw new Error("Refresh the page to check your organizations.");
  return { id, name, slug };
}

function SponsorshipForm({ offer, token }: { offer: OrganizationsPreviewSponsorshipResponse; token: string }) {
  const queryClient = useQueryClient();
  const [organizations, setOrganizations] = useState(() => parseAccountOrganizations(offer.organizations));
  const [selectedId, setSelectedId] = useState(organizations.length ? "" : "new");
  const [name, setName] = useState("");
  const creating = selectedId === "new";
  const selected = organizations.find((org) => org.id === selectedId);
  const create = useMutation({
    mutationFn: createOrganization,
    onSuccess: (organization) => {
      setOrganizations((previous) => [...previous, organization]);
      setSelectedId(organization.id);
      setName("");
      void queryClient.invalidateQueries({ queryKey: accountOrganizationsQueryKey });
    },
  });
  const activate = useMutation({
    mutationFn: async (organization: AccountOrganization) => {
      await organizationsRedeemSponsorship(
        withOrganizationHeader({
          organizationId: organization.id,
          path: { id: organization.id },
          body: { token },
        }),
      );
      return organization;
    },
    onSuccess: () => {
      if (readToken() === token) sessionStorage.removeItem(tokenKey);
    },
  });
  if (activate.data) {
    return (
      <LoginLayout
        heading="Sponsorship active"
        subheading={`${activate.data.name} now has the ${offer.planName} plan.`}
        logoHref="/"
      >
        <Button className="w-full" asChild>
          <a href={`/${organizationRouteId(activate.data)}`}>Open organization</a>
        </Button>
      </LoginLayout>
    );
  }

  const busy = create.isPending || activate.isPending;
  const error = create.error || activate.error;
  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (busy) return;
    if (creating && name.trim()) create.mutate(name.trim());
    if (selected) activate.mutate(selected);
  };
  return (
    <LoginLayout
      heading="Activate sponsorship"
      subheading="Use this link once for an organization you manage. No card is required."
    >
      <form className="space-y-5" onSubmit={submit}>
        <SponsorshipTerms offer={offer} />
        {!organizations.length && (
          <p className="text-sm">You have no eligible organizations. Create one to continue.</p>
        )}
        {organizations.length > 0 && (
          <div className="space-y-2">
            <Label htmlFor="sponsor-org">Organization</Label>
            <Select
              disabled={busy}
              value={selectedId}
              onValueChange={(id) => {
                create.reset();
                activate.reset();
                setSelectedId(id);
              }}
            >
              <SelectTrigger id="sponsor-org" className="w-full">
                <SelectValue placeholder="Select an organization" />
              </SelectTrigger>
              <SelectContent>
                {organizations.map((org) => (
                  <SelectItem key={org.id} value={org.id}>
                    {org.name}
                  </SelectItem>
                ))}
                <SelectItem value="new">Create a new organization</SelectItem>
              </SelectContent>
            </Select>
          </div>
        )}
        {creating && (
          <div className="space-y-2">
            <Label htmlFor="sponsor-name">Organization name</Label>
            <Input
              id="sponsor-name"
              required
              disabled={busy}
              value={name}
              onChange={(event) => setName(event.target.value)}
            />
          </div>
        )}
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {getApiErrorMessage(error, "SuperPlane could not complete this request. Try again.")}
          </p>
        )}
        <LoadingButton type="submit" className="w-full" loading={busy} disabled={creating ? !name.trim() : !selected}>
          {creating ? "Create organization" : "Activate sponsorship"}
        </LoadingButton>
      </form>
    </LoginLayout>
  );
}
