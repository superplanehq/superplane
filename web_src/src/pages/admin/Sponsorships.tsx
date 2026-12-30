import { useQuery } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { useState } from "react";
import { Link } from "react-router";
import {
  adminOrganizationsCreateSponsorship,
  adminOrganizationsEndSponsorship,
  adminOrganizationsExtendSponsorship,
  adminOrganizationsListSponsorships,
  adminOrganizationsRevokeSponsorship,
} from "@/api-client/sdk.gen";
import type { OrganizationsSponsorship } from "@/api-client/types.gen";
import { Table, TableHead, TableBody, TableRow, TableHeader, TableCell } from "@/components/Table/table";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { LoadingButton } from "@/components/ui/loading-button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useReportPageReady } from "@/hooks/useReportPageReady";
import { getApiErrorMessage } from "@/lib/errors";
import { centsToDollarInput } from "@/lib/hostedCredit";
import { showErrorToast } from "@/lib/toast";
import { CopyButton } from "@/ui/CopyButton";
import { billingCatalogRequest, hasMonthlySponsorshipCredits, type BillingPlan } from "./billingPlansApi";
import { formatDate, formatDateTime } from "./formatDate";

type Action = { kind: "create" } | { kind: "revoke" | "extend" | "end"; sponsorship: OrganizationsSponsorship };

async function loadSponsorships() {
  const [response, plans] = await Promise.all([
    adminOrganizationsListSponsorships(),
    billingCatalogRequest<BillingPlan[]>("billing-plans"),
  ]);
  return { sponsorships: response.data?.sponsorships ?? [], plans: plans.filter(hasMonthlySponsorshipCredits) };
}

export function Sponsorships() {
  const [action, setAction] = useState<Action | null>(null);
  const { data, error, isPending, refetch } = useQuery({
    queryKey: ["admin", "sponsorships"],
    queryFn: loadSponsorships,
    staleTime: 0,
    gcTime: 0,
  });
  useReportPageReady(!isPending, { failed: !!error });

  return (
    <div className="space-y-6 p-6">
      <header className="flex flex-wrap items-center justify-between gap-4">
        <div className="space-y-2">
          <h1 className="text-xl font-semibold">Sponsorships</h1>
          <p className="text-sm text-muted-foreground">
            Sponsor monthly credits for a set term. Organizations keep their plan when the credits stop.
          </p>
        </div>
        {data && (
          <Button disabled={!data.plans.length} onClick={() => setAction({ kind: "create" })}>
            <Plus aria-hidden="true" />
            Create sponsorship
          </Button>
        )}
      </header>
      {isPending && <p className="py-12 text-center text-sm text-muted-foreground">Loading sponsorships...</p>}
      {error && (
        <div role="alert" className="flex items-center justify-between gap-4 rounded-lg border p-4 text-sm">
          {getApiErrorMessage(error, "Could not load sponsorships.")}
          <Button variant="outline" onClick={() => void refetch()}>
            Try again
          </Button>
        </div>
      )}
      {data && !data.plans.length && (
        <p className="rounded-lg border p-4 text-sm">
          Set monthly credits on a{" "}
          <Link className="underline" to="/admin/billing-plans">
            private billing plan
          </Link>{" "}
          with no subscription fee or card requirement.
        </p>
      )}
      {data && <SponsorshipsTable sponsorships={data.sponsorships} onAction={setAction} />}
      {action && data && (
        <SponsorshipDialog
          action={action}
          plans={data.plans}
          onClose={() => setAction(null)}
          onSaved={() => void refetch()}
        />
      )}
    </div>
  );
}

function SponsorshipsTable({
  sponsorships,
  onAction,
}: {
  sponsorships: OrganizationsSponsorship[];
  onAction: (action: Action) => void;
}) {
  return (
    <div className="overflow-x-auto rounded-lg border px-6">
      <Table aria-label="Sponsorships" bleed>
        <TableHead>
          <TableRow>
            <TableHeader>Project</TableHeader>
            <TableHeader>Plan</TableHeader>
            <TableHeader>Status</TableHeader>
            <TableHeader>Organization</TableHeader>
            <TableHeader>Redeemed by</TableHeader>
            <TableHeader>Term</TableHeader>
            <TableHeader>
              <span className="sr-only">Actions</span>
            </TableHeader>
          </TableRow>
        </TableHead>
        <TableBody>
          {!sponsorships.length && (
            <TableRow>
              <TableCell colSpan={7} className="text-center text-muted-foreground">
                No sponsorships yet. Create a sponsorship to get a link.
              </TableCell>
            </TableRow>
          )}
          {sponsorships.map((sponsorship) => (
            <TableRow key={sponsorship.id}>
              <TableCell>
                <div className="font-medium">{sponsorship.project || sponsorship.id?.slice(0, 8)}</div>
                <div className="text-xs text-muted-foreground">Created {formatDateTime(sponsorship.createdAt)}</div>
              </TableCell>
              <TableCell>
                {sponsorship.planName || "Plan unavailable"}
                {sponsorship.creditAmountCents && (
                  <div className="text-xs text-muted-foreground">
                    ${centsToDollarInput(Number(sponsorship.creditAmountCents))} per month
                  </div>
                )}
              </TableCell>
              <TableCell>
                <Badge className="capitalize" variant="outline">
                  {sponsorship.status}
                </Badge>
              </TableCell>
              <TableCell>
                {sponsorship.organizationId ? (
                  <Link to={`/admin/organizations/${sponsorship.organizationId}`} className="underline">
                    {sponsorship.organizationName || sponsorship.organizationId}
                  </Link>
                ) : (
                  "—"
                )}
              </TableCell>
              <TableCell>
                {sponsorship.redeemedByEmail || "—"}
                {sponsorship.redeemedAt && (
                  <div className="text-xs text-muted-foreground">{formatDateTime(sponsorship.redeemedAt)}</div>
                )}
              </TableCell>
              <TableCell>
                {sponsorship.months} {sponsorship.months === 1 ? "month" : "months"}
                {sponsorship.endsAt && (
                  <div className="text-xs text-muted-foreground">Term end · {formatDate(sponsorship.endsAt)}</div>
                )}
              </TableCell>
              <TableCell>
                <div className="flex justify-end gap-1">
                  {sponsorship.status === "pending" && (
                    <Button size="sm" variant="ghost" onClick={() => onAction({ kind: "revoke", sponsorship })}>
                      Revoke
                    </Button>
                  )}
                  {sponsorship.status === "active" && (
                    <>
                      <Button size="sm" variant="outline" onClick={() => onAction({ kind: "extend", sponsorship })}>
                        Extend
                      </Button>
                      <Button size="sm" variant="ghost" onClick={() => onAction({ kind: "end", sponsorship })}>
                        End
                      </Button>
                    </>
                  )}
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  );
}

const labels = { create: "Create link", revoke: "Revoke link", end: "End sponsorship", extend: "Extend sponsorship" };
const description = {
  create: "Any organization admin with this link can activate the plan for one eligible organization.",
  revoke: "This link will stop working immediately. You cannot undo this action.",
  end: "Future credits will stop. The organization keeps its plan and can use the current credits until they expire.",
  extend: "Add months to the current term. The monthly refresh date stays the same.",
};

function SponsorshipDialog({
  action,
  plans,
  onClose,
  onSaved,
}: {
  action: Action;
  plans: BillingPlan[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [planId, setPlanId] = useState("");
  const [link, setLink] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const { kind } = action;
  const destructive = kind === "end" || kind === "revoke";
  const target =
    action.kind === "create"
      ? ""
      : action.sponsorship.project || action.sponsorship.organizationName || action.sponsorship.id?.slice(0, 8);

  async function submit(fields: FormData) {
    if (saving) return;
    setSaving(true);
    setError("");
    const months = Number(fields.get("months"));
    try {
      if (action.kind === "create") {
        const project = String(fields.get("project") ?? "").trim();
        const { data } = await adminOrganizationsCreateSponsorship({ body: { project, planId, months } });
        if (!data?.token) throw new Error("The link is unavailable. Check the sponsorship list before you try again.");
        setLink(`${window.location.origin}/invitations/sponsorship/redeem#${data.token}`);
      } else {
        if (!action.sponsorship.id) throw new Error("Reload the sponsorship list and try again.");
        const path = { id: action.sponsorship.id };
        if (action.kind === "extend") await adminOrganizationsExtendSponsorship({ path, body: { months } });
        if (action.kind === "revoke") await adminOrganizationsRevokeSponsorship({ path, body: {} });
        if (action.kind === "end") await adminOrganizationsEndSponsorship({ path, body: {} });
        onClose();
      }
      onSaved();
    } catch (cause) {
      setError(getApiErrorMessage(cause, "Could not save the sponsorship. Try again."));
    } finally {
      setSaving(false);
    }
  }

  if (link) return <SponsorshipLink link={link} onClose={onClose} />;

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !saving) onClose();
      }}
    >
      <DialogContent showCloseButton={!saving}>
        <DialogHeader>
          <DialogTitle>{kind === "create" ? "Create sponsorship" : `${labels[kind]} for ${target}?`}</DialogTitle>
          <DialogDescription>{description[kind]}</DialogDescription>
        </DialogHeader>
        <form
          className="space-y-4"
          onSubmit={(event) => {
            event.preventDefault();
            void submit(new FormData(event.currentTarget));
          }}
        >
          {kind === "create" && <CreateFields plans={plans} planId={planId} onPlanChange={setPlanId} saving={saving} />}
          {!destructive && (
            <div className="space-y-2">
              <Label htmlFor="months">{kind === "create" ? "Duration (months)" : "Additional months"}</Label>
              <Input
                id="months"
                name="months"
                type="number"
                min={1}
                max={120}
                required
                defaultValue={6}
                disabled={saving}
              />
            </div>
          )}
          {error && (
            <p role="alert" className="text-sm text-destructive">
              {error}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={saving} onClick={onClose}>
              Cancel
            </Button>
            <LoadingButton
              type="submit"
              variant={destructive ? "destructive" : "default"}
              disabled={kind === "create" && !planId}
              loading={saving}
            >
              {labels[kind]}
            </LoadingButton>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function CreateFields({
  plans,
  planId,
  onPlanChange,
  saving,
}: {
  plans: BillingPlan[];
  planId: string;
  onPlanChange: (value: string) => void;
  saving: boolean;
}) {
  return (
    <>
      <div className="space-y-2">
        <Label htmlFor="project">Project name</Label>
        <Input id="project" name="project" placeholder="Optional" maxLength={200} disabled={saving} />
      </div>
      <div className="space-y-2">
        <Label htmlFor="plan">Billing plan</Label>
        <Select value={planId} onValueChange={onPlanChange} disabled={saving}>
          <SelectTrigger id="plan" className="w-full">
            <SelectValue placeholder="Select a plan" />
          </SelectTrigger>
          <SelectContent>
            {plans.map((plan) => (
              <SelectItem key={plan.id} value={plan.id!}>
                {plan.name} · ${centsToDollarInput(plan.credit_amount_cents)} per month
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
    </>
  );
}

function SponsorshipLink({ link, onClose }: { link: string; onClose: () => void }) {
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent onInteractOutside={(event) => event.preventDefault()}>
        <DialogHeader>
          <DialogTitle>Copy the sponsorship link</DialogTitle>
          <DialogDescription>
            SuperPlane shows this link only once. Share it only with the intended recipient.
          </DialogDescription>
        </DialogHeader>
        <div className="ph-no-capture flex items-start gap-2 rounded-md border bg-muted/40 p-3">
          <code className="flex-1 break-all text-xs leading-5">{link}</code>
          <CopyButton
            variant="button"
            text={link}
            onCopyError={() => showErrorToast("Select the link and copy it manually.")}
          >
            Copy link
          </CopyButton>
        </div>
        <DialogFooter>
          <Button onClick={onClose}>Done</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
