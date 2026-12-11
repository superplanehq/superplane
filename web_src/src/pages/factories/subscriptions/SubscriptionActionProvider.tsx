import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { IntegrationIcon } from "@/ui/componentSidebar/integrationIcons";
import { SubscriptionConnectionSetupDialog } from "./SubscriptionConnectionSetupDialog";
import { MODEL_SOURCE_UNAVAILABLE, subscriptionAgent, type SubscriptionProvider } from "@/lib/subscriptionAssignment";
import { useClaudeSubscriptionAccess } from "@/hooks/useClaudeSubscriptionAccess";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import { ClaudeSubscriptionAccessContext, SubscriptionActionContext } from "./subscriptionActionContext";

type PendingConnection = {
  organizationId: string;
  factoryId: string;
  provider: SubscriptionProvider;
  stage: "prompt" | "setup";
  resolve: (connected: boolean | undefined) => void;
};

export function SubscriptionActionProvider({ children }: { children: ReactNode }) {
  const layout = useOptionalFactoriesLayout();
  const access = useClaudeSubscriptionAccess(layout?.organizationId);
  const [pending, setPending] = useState<PendingConnection | null>(null);
  const pendingRef = useRef(pending);
  const requestConnection = useCallback(
    (
      organizationId: string,
      factoryId: string,
      provider: SubscriptionProvider,
      stage: PendingConnection["stage"] = "prompt",
    ) =>
      new Promise<boolean | undefined>((resolve) => {
        if (pendingRef.current) {
          resolve(undefined);
          return;
        }
        const next: PendingConnection = { organizationId, factoryId, provider, stage, resolve };
        pendingRef.current = next;
        setPending(next);
      }),
    [],
  );
  const finish = useCallback((connected: boolean | undefined) => {
    const current = pendingRef.current;
    pendingRef.current = null;
    setPending(null);
    current?.resolve(connected);
  }, []);
  useEffect(() => () => pendingRef.current?.resolve(undefined), []);

  const blocked = pending?.provider === "claude" && access.enabled !== true;
  return (
    <ClaudeSubscriptionAccessContext.Provider value={access}>
      <SubscriptionActionContext.Provider value={requestConnection}>
        {children}
        <Dialog
          open={blocked || pending?.stage === "prompt"}
          onOpenChange={(open) => {
            if (!open) finish(false);
          }}
        >
          <SubscriptionPrompt
            provider={pending?.provider ?? "codex"}
            accessBlock={blocked ? access : undefined}
            onCancel={() => finish(false)}
            onConnect={() => setPending((current) => (current ? { ...current, stage: "setup" } : null))}
          />
        </Dialog>
        {pending && !blocked ? (
          <SubscriptionConnectionSetupDialog
            provider={pending.provider}
            organizationId={pending.organizationId}
            factoryId={pending.factoryId}
            open={pending.stage === "setup"}
            onOpenChange={(open) => {
              if (!open) finish(false);
            }}
            onConnected={() => finish(true)}
          />
        ) : null}
      </SubscriptionActionContext.Provider>
    </ClaudeSubscriptionAccessContext.Provider>
  );
}

function SubscriptionPrompt({
  provider,
  accessBlock,
  onCancel,
  onConnect,
}: {
  provider: SubscriptionProvider;
  accessBlock?: ReturnType<typeof useClaudeSubscriptionAccess>;
  onCancel: () => void;
  onConnect: () => void;
}) {
  const name = subscriptionAgent[provider];
  const revoked = accessBlock?.enabled === false;
  const accessMessage = revoked ? MODEL_SOURCE_UNAVAILABLE : accessBlock?.message;
  const retry = accessBlock?.retry;
  return (
    <DialogContent className="sm:max-w-md">
      <IntegrationIcon integrationName={provider === "claude" ? "claude" : "openai"} className="size-9" size={36} />
      <DialogHeader>
        <DialogTitle>{accessBlock ? "Claude subscription access" : `Connect ${name} to continue`}</DialogTitle>
        <DialogDescription>
          {accessMessage ??
            `This workspace uses ${name} subscriptions. Connect your ${name} account to take ownership of this task.`}
        </DialogDescription>
      </DialogHeader>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onCancel}>
          {revoked ? "Close" : "Cancel"}
        </Button>
        {retry ? (
          <Button type="button" onClick={retry}>
            Try again
          </Button>
        ) : null}
        {!accessBlock ? (
          <Button type="button" onClick={onConnect}>
            Connect {name}
          </Button>
        ) : null}
      </DialogFooter>
    </DialogContent>
  );
}
