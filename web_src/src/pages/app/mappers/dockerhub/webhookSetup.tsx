import { canvasesInvokeNodeTriggerHook } from "@/api-client";
import { Button } from "@/components/ui/button";
import { usePermissions } from "@/contexts/usePermissions";
import { useCanvasId } from "@/hooks/useCanvasId";
import { showErrorToast, showSuccessToast } from "@/lib/toast";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { useCallback, useState } from "react";

export function DockerHubWebhookSetup({
  nodeId,
  repository,
  hasWebhook,
}: {
  nodeId: string;
  repository?: string;
  hasWebhook: boolean;
}) {
  const canvasId = useCanvasId();
  const { canAct } = usePermissions();
  const canCopyWebhook = canAct("canvases", "update");
  const [copying, setCopying] = useState(false);

  const copyWebhookURL = useCallback(async () => {
    if (!canvasId || !canCopyWebhook) return;
    setCopying(true);
    try {
      if (!navigator.clipboard || typeof ClipboardItem === "undefined") {
        showErrorToast("Clipboard access is unavailable. Open SuperPlane over HTTPS and try again.");
        return;
      }
      const destination = canvasesInvokeNodeTriggerHook(
        withOrganizationHeader({
          path: { canvasId, nodeId, hookName: "copyWebhookUrl" },
          body: { parameters: {} },
        }),
      ).then((response) => {
        const url = response.data?.result?.webhookUrl;
        if (typeof url !== "string" || !url) throw new Error("Webhook URL unavailable");
        return new Blob([url], { type: "text/plain" });
      });
      // Start copying while the click still grants clipboard access.
      await Promise.all([destination, navigator.clipboard.write([new ClipboardItem({ "text/plain": destination })])]);
      showSuccessToast("Webhook URL copied.");
    } catch {
      showErrorToast("Could not copy the webhook URL. Check that the canvas is published and uses HTTPS.");
    } finally {
      setCopying(false);
    }
  }, [canvasId, canCopyWebhook, nodeId]);

  return (
    <div className="space-y-2 border-t border-gray-200 pt-4 dark:border-gray-700">
      <p className="text-sm font-medium">Docker Hub webhook setup</p>
      {!hasWebhook ? (
        <p className="text-xs text-muted-foreground">Publish the canvas to create the webhook URL.</p>
      ) : canCopyWebhook && canvasId && repository ? (
        <>
          <p className="text-xs text-muted-foreground">
            Paste the full URL into the{" "}
            <a
              className="underline"
              href={`https://hub.docker.com/repository/docker/${repository}/webhooks`}
              target="_blank"
              rel="noopener noreferrer"
            >
              Docker Hub repository webhook
            </a>
            . Keep the URL private.
          </p>
          <Button type="button" size="sm" variant="outline" disabled={copying} onClick={copyWebhookURL}>
            {copying ? "Copying webhook URL…" : "Copy authenticated webhook URL"}
          </Button>
        </>
      ) : (
        <p className="text-xs text-muted-foreground">A canvas maintainer can copy the authenticated webhook URL.</p>
      )}
    </div>
  );
}
