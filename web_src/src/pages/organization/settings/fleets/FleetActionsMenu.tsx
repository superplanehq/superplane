import { useEffect, useRef, useState } from "react";
import { organizationsUpdateRunnerFleet, type SuperplaneOrganizationsFleet } from "@/api-client";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogFooter,
} from "@/components/ui/dialog";
import { Ellipsis } from "lucide-react";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/ui/dropdownMenu";
import { DeleteFleetDialog } from "./DeleteFleetDialog";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

const menuItemClass = "cursor-pointer hover:bg-foreground/10 focus:bg-foreground/10";

function DisableFleetDialog({
  fleetId,
  open,
  saving,
  error,
  onOpenChange,
  onConfirm,
}: {
  fleetId: string | undefined;
  open: boolean;
  saving: boolean;
  error: string;
  onOpenChange: (open: boolean) => void;
  onConfirm: () => void;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Disable fleet?</DialogTitle>
          <DialogDescription>
            Disabling {fleetId} stops new work and runner registration. Active work continues.
          </DialogDescription>
        </DialogHeader>
        {error && (
          <p role="alert" className="text-[12px] text-destructive">
            {error}
          </p>
        )}
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)} disabled={saving}>
            Keep fleet enabled
          </Button>
          <Button variant="destructive" onClick={onConfirm} disabled={saving}>
            {saving ? "Disabling…" : "Confirm disable"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function FleetActionsMenu({
  organizationId,
  fleet,
  refresh,
  basePath,
  canConfigure,
  onConnect,
}: {
  organizationId: string;
  fleet: SuperplaneOrganizationsFleet;
  refresh: () => void;
  basePath: string;
  canConfigure: boolean;
  onConnect: () => void;
}) {
  const [deleting, setDeleting] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const abort = useRef<AbortController | null>(null);
  useEffect(() => () => abort.current?.abort(), []);
  const saveEnabled = async (enabled: boolean) => {
    if (saving || !fleet.id) return;
    const request = new AbortController();
    abort.current = request;
    setSaving(true);
    setError("");
    try {
      await organizationsUpdateRunnerFleet(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId, fleetId: fleet.id },
          body: { enabled },
          signal: request.signal,
        }),
      );
      if (!request.signal.aborted) {
        setConfirming(false);
        refresh();
      }
    } catch {
      if (!request.signal.aborted)
        setError(`Could not ${enabled ? "enable" : "disable"} the fleet. Check access and retry.`);
    } finally {
      if (!request.signal.aborted) setSaving(false);
    }
  };
  return (
    <div className="relative">
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger asChild>
          <Button size="icon-sm" variant="ghost" aria-label="Fleet actions">
            <Ellipsis aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          {canConfigure && (
            <>
              {fleet.enabled && (
                <DropdownMenuItem className={menuItemClass} onSelect={onConnect}>
                  Connect runner
                </DropdownMenuItem>
              )}
              <DropdownMenuItem
                className={menuItemClass}
                disabled={saving}
                onSelect={() => (fleet.enabled ? setConfirming(true) : void saveEnabled(true))}
              >
                {fleet.enabled ? "Disable fleet" : "Enable fleet"}
              </DropdownMenuItem>
              <DropdownMenuSeparator />
            </>
          )}
          <DropdownMenuItem
            className={`${menuItemClass} text-destructive focus:text-destructive`}
            onSelect={() => setDeleting(true)}
          >
            Delete fleet
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      {deleting && (
        <DeleteFleetDialog
          organizationId={organizationId}
          fleetId={fleet.id!}
          basePath={basePath}
          onClose={() => setDeleting(false)}
        />
      )}
      <DisableFleetDialog
        fleetId={fleet.id}
        open={confirming && canConfigure}
        saving={saving}
        error={error}
        onOpenChange={(open: boolean) => {
          if (!saving) setConfirming(open);
        }}
        onConfirm={() => void saveEnabled(false)}
      />
      {error && !confirming && (
        <p role="alert" className="mt-2 max-w-64 text-[12px] text-destructive">
          {error}
        </p>
      )}
    </div>
  );
}
