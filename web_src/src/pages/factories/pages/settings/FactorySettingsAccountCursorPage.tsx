import { type ReactNode, useLayoutEffect, useRef, useState } from "react";

import type { MeCursorConnection } from "@/api-client";
import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { usePermissions } from "@/contexts/usePermissions";
import {
  cursorLoginUrl,
  cursorSignInErrorMessage,
  newCursorAttemptId,
  useCursorConnection,
} from "@/hooks/useCursorConnection";
import { useCursorSubscriptionAccess } from "@/hooks/useCursorSubscriptionAccess";
import { useIsSupportSession } from "@/hooks/useSupportSession";
import { SUPPORT_SESSION_READ_ONLY_MESSAGE } from "@/lib/supportSession";

import { ClaudeSubscriptionAccessNotice } from "../../subscriptions/ClaudeSubscriptionAccessNotice";
import { CursorSignInDialog } from "./CursorSignInDialog";
import { CursorUsageCard } from "./CursorUsageCard";
import { FactorySettingsCard, FactorySettingsPageFrame } from "./FactorySettingsCard";
import { useFactorySettingsLayout } from "./factorySettingsLayoutContext";

const statusLabels = new Map([
  ["disconnected", "Not connected"],
  ["pending", "Sign-in pending"],
  ["ready", "Connected"],
  ["reconnect_required", "Reconnect required"],
]);

export function CursorAccountRoute() {
  const { organizationId } = useFactorySettingsLayout();
  const access = useCursorSubscriptionAccess(organizationId);
  if (access.message) {
    return (
      <FactorySettingsPageFrame title="Grok Build">
        <ClaudeSubscriptionAccessNotice {...access} />
      </FactorySettingsPageFrame>
    );
  }
  return <FactorySettingsAccountCursorPage enabled={access.enabled === true} />;
}

export function FactorySettingsAccountCursorPage({ enabled = true }: { enabled?: boolean } = {}) {
  const { organizationId } = useFactorySettingsLayout();
  const { currentUserId, isLoading } = usePermissions();
  const supportSession = useIsSupportSession();

  return (
    <FactorySettingsPageFrame title="Grok Build">
      {!supportSession && currentUserId && organizationId ? (
        <CursorSettings
          key={`${organizationId}:${currentUserId}`}
          organizationId={organizationId}
          memberId={currentUserId}
          enabled={enabled}
        />
      ) : (
        <CursorConnectionCard>
          <p role="status" className="text-sm text-muted-foreground">
            {supportSession
              ? SUPPORT_SESSION_READ_ONLY_MESSAGE
              : isLoading
                ? "Loading Grok Build connection…"
                : "Sign in as an organization member to manage your Grok Build connection."}
          </p>
        </CursorConnectionCard>
      )}
    </FactorySettingsPageFrame>
  );
}

function CursorConnectionCard({ children }: { children: ReactNode }) {
  return (
    <FactorySettingsCard
      title="Your Grok Build connection"
      description="Manage your personal Grok Build connection for this organization’s workspaces."
    >
      <div className="space-y-2">{children}</div>
    </FactorySettingsCard>
  );
}

function canStartSignIn(enabled: boolean, query: ReturnType<typeof useCursorConnection>["query"]) {
  return enabled && query.data?.available === true && !query.isError;
}

function showConnectionUsage(connection?: MeCursorConnection): connection is MeCursorConnection {
  return connection?.status === "ready" || connection?.status === "reconnect_required";
}

function signInAttemptKey(connection?: MeCursorConnection) {
  return connection?.attemptId ?? connection?.attemptExpiresAt ?? "";
}

function CursorSettings({
  organizationId,
  memberId,
  enabled,
}: {
  organizationId: string;
  memberId: string;
  enabled: boolean;
}) {
  // A pending request can finish after the member leaves this account.
  const signInAllowed = useRef(false);
  useLayoutEffect(() => {
    signInAllowed.current = enabled;
    return () => {
      signInAllowed.current = false;
    };
  }, [enabled]);
  // Keep status available so members can disconnect after access is disabled.
  const { query, change, refresh, busyAction } = useCursorConnection(
    organizationId,
    memberId,
    true,
    () => signInAllowed.current,
  );
  const [viewedAttempt, setViewedAttempt] = useState<string | null>(null);
  const connection = query.data;
  const pending = connection?.status === "pending";
  const attemptId = connection?.attemptId;
  const attempt = signInAttemptKey(connection);
  const showSignIn = pending && viewedAttempt === attempt;
  const error = change.isError
    ? cursorSignInErrorMessage(change.error, "SuperPlane could not confirm the change. Check the status and try again.")
    : undefined;

  const start = () => {
    change.mutate(
      { type: "start", attemptId: newCursorAttemptId() },
      {
        onSuccess: ({ connection: started }) => {
          if (started.status === "pending") setViewedAttempt(signInAttemptKey(started));
        },
      },
    );
  };

  return (
    <>
      <CursorConnectionCard>
        {query.isPending ? (
          <p role="status" className="text-sm text-muted-foreground">
            Loading Grok Build connection…
          </p>
        ) : null}
        {connection ? (
          <CursorConnectionRow
            connection={connection}
            refresh={refresh}
            busyAction={busyAction}
            canStart={canStartSignIn(enabled, query)}
            onStart={start}
            onView={() => setViewedAttempt(attempt)}
            onDisconnect={() => {
              refresh.reset();
              change.mutate("disconnect");
            }}
          />
        ) : null}
        {pending ? (
          <CursorSignInDialog
            open={showSignIn}
            available={enabled && connection.available === true}
            loginUrl={cursorLoginUrl(connection.loginUrl)}
            canceling={change.isPending}
            error={error}
            onClose={() => setViewedAttempt(null)}
            onCancel={
              attemptId
                ? () => change.mutate({ type: "cancel", attemptId }, { onSuccess: () => setViewedAttempt(null) })
                : undefined
            }
          />
        ) : null}
        <CursorConnectionErrors query={query} error={showSignIn ? undefined : error} />
      </CursorConnectionCard>
      {enabled && showConnectionUsage(connection) ? (
        <CursorUsageCard organizationId={organizationId} memberId={memberId} connection={connection} />
      ) : null}
    </>
  );
}

function CursorConnectionErrors({
  query,
  error,
}: {
  query: ReturnType<typeof useCursorConnection>["query"];
  error?: string;
}) {
  return (
    <>
      {query.isError ? (
        <div className="flex flex-wrap items-center gap-2">
          <p role="alert" className="text-sm text-destructive">
            SuperPlane could not load the Grok Build connection.
          </p>
          <Button variant="outline" size="sm" onClick={() => void query.refetch()}>
            Try again
          </Button>
        </div>
      ) : null}
      {error ? (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      ) : null}
    </>
  );
}

type ModelRefresh = ReturnType<typeof useCursorConnection>["refresh"];

function CursorRefreshStatus({ refresh }: { refresh: ModelRefresh }) {
  if (refresh.isError) {
    return (
      <p role="alert" className="text-sm text-destructive">
        SuperPlane could not refresh Grok Build models. Try again later.
      </p>
    );
  }
  if (!refresh.data) return null;
  const { status, retryAt } = refresh.data;
  if (status === "refreshed")
    return (
      <p role="status" className="text-sm">
        Grok Build models updated.
      </p>
    );
  const retry = retryAt ? new Date(retryAt).toLocaleString() : undefined;
  return (
    <p role="status" className="text-sm text-muted-foreground">
      {status === "refreshing"
        ? "A refresh is in progress. Check the model list again shortly."
        : retry
          ? `Try again after ${retry}.`
          : "Please try again later."}
    </p>
  );
}

function CursorConnectionRow({
  refresh,
  connection,
  busyAction,
  canStart,
  onStart,
  onView,
  onDisconnect,
}: {
  connection: MeCursorConnection;
  refresh: ModelRefresh;
  busyAction?: "start" | "cancel" | "disconnect";
  canStart: boolean;
  onStart: () => void;
  onView: () => void;
  onDisconnect: () => void;
}) {
  const status = connection.status ?? "";
  const reconnect = status === "reconnect_required";

  return (
    <div className="flex flex-col gap-3 rounded-md border border-border bg-muted/40 px-3 py-2 sm:flex-row sm:items-center sm:justify-between">
      <div>
        <p role="status" className="text-[13px] font-medium">
          {statusLabels.get(status) ?? "Status unavailable"}
        </p>
        {status === "ready" ? <CursorRefreshStatus refresh={refresh} /> : null}
        {reconnect ? (
          <p className="mt-0.5 text-xs text-muted-foreground">Reconnect Grok Build before you start another task.</p>
        ) : null}
        {!canStart ? (
          <p className="mt-0.5 text-xs text-muted-foreground">New Grok Build sign-ins are unavailable.</p>
        ) : null}
      </div>
      <div className="flex flex-wrap gap-2">
        {status === "pending" ? (
          <Button variant="outline" size="sm" onClick={onView}>
            View sign-in
          </Button>
        ) : null}
        {status === "disconnected" || reconnect ? (
          <LoadingButton
            variant="outline"
            size="sm"
            disabled={Boolean(busyAction) || !canStart}
            loading={busyAction === "start"}
            onClick={onStart}
          >
            {reconnect ? "Reconnect Grok Build" : "Connect Grok Build"}
          </LoadingButton>
        ) : null}
        {status === "ready" && canStart ? (
          <LoadingButton
            variant="outline"
            size="sm"
            disabled={Boolean(busyAction)}
            loading={refresh.isPending}
            onClick={() => refresh.mutate()}
          >
            Refresh models
          </LoadingButton>
        ) : null}
        {status === "ready" || reconnect ? (
          <LoadingButton
            variant="outline"
            size="sm"
            disabled={Boolean(busyAction)}
            loading={busyAction === "disconnect"}
            onClick={onDisconnect}
          >
            Disconnect Grok Build
          </LoadingButton>
        ) : null}
      </div>
    </div>
  );
}
