import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { DialogFooter } from "@/components/ui/dialog";

interface IntegrationCreateDialogFooterProps {
  pendingWebhookSetup: { id: string; webhookUrl: string; config: Record<string, unknown> } | null;
  hasBrowserAction: boolean;
  canSaveBrowserAction: boolean;
  mutationPending: boolean;
  isCreatePending: boolean;
  canSubmit: boolean;
  onCompleteWebhookSetup: () => Promise<void>;
  onBrowserActionConfigSave: () => Promise<void>;
  onSubmit: () => Promise<void>;
  onClose: () => void;
}

export function IntegrationCreateDialogFooter({
  pendingWebhookSetup,
  hasBrowserAction,
  canSaveBrowserAction,
  mutationPending,
  isCreatePending,
  canSubmit,
  onCompleteWebhookSetup,
  onBrowserActionConfigSave,
  onSubmit,
  onClose,
}: IntegrationCreateDialogFooterProps) {
  if (pendingWebhookSetup) {
    return (
      <DialogFooter className="gap-2 sm:justify-start mt-6">
        <LoadingButton
          color="blue"
          onClick={() => void onCompleteWebhookSetup()}
          loading={mutationPending}
          loadingText="Completing..."
          className="flex items-center gap-2"
        >
          Complete setup
        </LoadingButton>
        <Button variant="outline" onClick={onClose} disabled={mutationPending}>
          Done
        </Button>
      </DialogFooter>
    );
  }

  if (hasBrowserAction) {
    return (
      <DialogFooter className="gap-2 sm:justify-start mt-6">
        {canSaveBrowserAction && (
          <LoadingButton
            color="blue"
            onClick={() => void onBrowserActionConfigSave()}
            disabled={!canSubmit}
            loading={mutationPending}
            loadingText="Saving..."
          >
            Save
          </LoadingButton>
        )}
        <Button variant="outline" onClick={onClose} disabled={mutationPending}>
          Cancel
        </Button>
      </DialogFooter>
    );
  }

  return (
    <DialogFooter className="gap-2 sm:justify-start mt-6">
      <LoadingButton
        color="blue"
        onClick={() => void onSubmit()}
        disabled={!canSubmit}
        loading={isCreatePending}
        loadingText="Connecting..."
        className="flex items-center gap-2"
      >
        Connect
      </LoadingButton>
      <Button variant="outline" onClick={onClose} disabled={isCreatePending}>
        Cancel
      </Button>
    </DialogFooter>
  );
}
