import { ExternalLink } from "lucide-react";
import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { DialogFooter } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import type { IntegrationCreateDialogProps } from ".";

interface IntegrationCreateDialogFooterProps {
  appearance: NonNullable<IntegrationCreateDialogProps["appearance"]>;
  openProviderName?: string;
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
  appearance,
  openProviderName,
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
  const footerClass = cn("mt-6 gap-2 sm:justify-start", appearance === "factories" && "sm:gap-3");
  if (pendingWebhookSetup) {
    return (
      <DialogFooter className={footerClass}>
        <LoadingButton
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
      <DialogFooter className={footerClass}>
        {canSaveBrowserAction && (
          <LoadingButton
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
    <DialogFooter className={footerClass}>
      <LoadingButton
        onClick={() => void onSubmit()}
        disabled={!canSubmit}
        loading={isCreatePending}
        loadingText={openProviderName ? `Opening ${openProviderName}...` : "Connecting..."}
        className="flex items-center gap-2"
      >
        {openProviderName ? (
          <>
            Open {openProviderName} <ExternalLink className="size-4" aria-hidden />
          </>
        ) : (
          "Connect"
        )}
      </LoadingButton>
      <Button variant="outline" onClick={onClose} disabled={isCreatePending}>
        Cancel
      </Button>
    </DialogFooter>
  );
}
