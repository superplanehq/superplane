import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "react-router";
import { organizationsDeleteRunnerFleet } from "@/api-client";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { useRefreshOrganizationFleets } from "@/hooks/useOrganizationFleetManagement";
import { organizationRunnerFleetsQueryKey } from "@/hooks/useOrganizationRunnerFleets";
import { getApiErrorMessage } from "@/lib/errors";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

export function DeleteFleetButton({
  organizationId,
  fleetId,
  basePath,
}: {
  organizationId: string;
  fleetId: string;
  basePath: string;
}) {
  const [open, setOpen] = useState(false);
  const navigate = useNavigate();
  const client = useQueryClient();
  const refresh = useRefreshOrganizationFleets(organizationId);
  const deletion = useMutation({
    mutationFn: () =>
      organizationsDeleteRunnerFleet(withOrganizationHeader({ organizationId, path: { id: organizationId, fleetId } })),
    onSuccess: () => {
      refresh();
      void client.invalidateQueries({ queryKey: organizationRunnerFleetsQueryKey(organizationId) });
    },
  });
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        onClick={() => {
          deletion.reset();
          setOpen(true);
        }}
      >
        Delete fleet
      </Button>
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!deletion.isPending) setOpen(next);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Delete {fleetId}?</DialogTitle>
            <DialogDescription>
              This removes the fleet from the organization. Task history stays available.
            </DialogDescription>
          </DialogHeader>
          {deletion.isError && (
            <p role="alert">{getApiErrorMessage(deletion.error, "Could not delete the fleet. Try again.")}</p>
          )}
          <DialogFooter>
            <Button variant="outline" disabled={deletion.isPending} onClick={() => setOpen(false)}>
              Keep fleet
            </Button>
            <Button
              variant="destructive"
              disabled={deletion.isPending}
              onClick={() =>
                deletion.mutate(undefined, {
                  onSuccess: () => void navigate(basePath, { replace: true }),
                })
              }
            >
              Delete fleet
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
