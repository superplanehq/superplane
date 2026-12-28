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

export function DeleteFleetDialog({
  organizationId,
  fleetId,
  basePath,
  onClose,
}: {
  organizationId: string;
  fleetId: string;
  basePath: string;
  onClose: () => void;
}) {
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
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !deletion.isPending) onClose();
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
          <Button variant="outline" disabled={deletion.isPending} onClick={onClose}>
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
  );
}
