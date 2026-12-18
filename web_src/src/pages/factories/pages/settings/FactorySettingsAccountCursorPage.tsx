import { useState } from "react";

import type { MeCursorConnection } from "@/api-client";
import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { usePermissions } from "@/contexts/usePermissions";
import { useCursorConnection } from "@/hooks/useCursorConnection";
import { useIsSupportSession } from "@/hooks/useSupportSession";
import { SUPPORT_SESSION_READ_ONLY_MESSAGE } from "@/lib/supportSession";

import { CursorSignInDialog } from "./CursorSignInDialog";
import { FactorySettingsCard, FactorySettingsPageFrame } from "./FactorySettingsCard";
import { useFactorySettingsLayout } from "./factorySettingsLayoutContext";

const statusLabels = new Map([
  ["disconnected", "Not connected"],
  ["pending", "Sign-in pending"],
  ["ready", "Connected"],
  ["reconnect_required", "Reconnect required"],
]);

function cursorLoginUrl(value: string | undefined) {
  if (!value || !URL.canParse(value)) return undefined;
  const url = new URL(value);
  return url.protocol === "https:" && !url.username && !url.password ? value : undefined;
}

export function FactorySettingsAccountCursorPage() {
  const { organizationId } = useFactorySettingsLayout();
  const { currentUserId, isLoading } = usePermissions();
  const supportSession = useIsSupportSession();

  return (
    <FactorySettingsPageFrame title="Cursor">
      <FactorySettingsCard
        title="Your Cursor connection"
        description="Manage your personal Cursor connection for this organization’s workspaces."
      >
        {supportSession ? (
          <p role="status" className="text-sm text-muted-foreground">
            {SUPPORT_SESSION_READ_ONLY_MESSAGE}
          </p>
        ) : currentUserId && organizationId ? (
          <CursorConnection
            key={`${organizationId}:${currentUserId}`}
            organizationId={organizationId}
            memberId={currentUserId}
          />
        ) : (
          <p role="status" className="text-sm text-muted-foreground">
            {isLoading
              ? "Loading Cursor connection…"
              : "Sign in as an organization member to manage your Cursor connection."}
          </p>
        )}
      </FactorySettingsCard>
    </FactorySettingsPageFrame>
  );
}

function CursorConnection({ organizationId, memberId }: { organizationId: string; memberId: string }) {
  const { query, change } = useCursorConnection(organizationId, memberId);
  const [viewedAttempt, setViewedAttempt] = useState<string | null>(null);
  const connection = query.data;
  const pending = connection?.status === "pending";
  const attempt = connection?.attemptExpiresAt ?? "";
  const showSignIn = pending && viewedAttempt === attempt;
  const error = change.isError ? "SuperPlane could not confirm the change. Check the status and try again." : undefined;

  const start = () => {
    change.mutate("start", {
      onSuccess: (started) => {
        if (started.status !== "pending") return;
        setViewedAttempt(started.attemptExpiresAt ?? "");
        const loginUrl = cursorLoginUrl(started.loginUrl);
        if (loginUrl) window.open(loginUrl, "_blank", "noopener,noreferrer");
      },
    });
  };

  return (
    <div className="space-y-2">
      {query.isPending ? (
        <p role="status" className="text-sm text-muted-foreground">
          Loading Cursor connection…
        </p>
      ) : null}
      {connection ? (
        <CursorConnectionRow
          connection={connection}
          busyAction={change.isPending ? change.variables : undefined}
          canStart={connection.available === true && !query.isError}
          onStart={start}
          onView={() => setViewedAttempt(attempt)}
          onDisconnect={() => change.mutate("disconnect")}
        />
      ) : null}
      {pending ? (
        <CursorSignInDialog
          open={showSignIn}
          loginUrl={cursorLoginUrl(connection?.loginUrl)}
          canceling={change.isPending}
          error={error}
          onClose={() => setViewedAttempt(null)}
          onCancel={() => change.mutate("cancel", { onSuccess: () => setViewedAttempt(null) })}
        />
      ) : null}
      {query.isError ? (
        <div className="flex flex-wrap items-center gap-2">
          <p role="alert" className="text-sm text-destructive">
            SuperPlane could not load the Cursor connection.
          </p>
          <Button variant="outline" size="sm" onClick={() => void query.refetch()}>
            Try again
          </Button>
        </div>
      ) : null}
      {error && !showSignIn ? (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      ) : null}
    </div>
  );
}

function CursorConnectionRow({
  connection,
  busyAction,
  canStart,
  onStart,
  onView,
  onDisconnect,
}: {
  connection: MeCursorConnection;
  busyAction?: ReturnType<typeof useCursorConnection>["change"]["variables"];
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
        {connection.available !== true ? (
          <p className="mt-0.5 text-xs text-muted-foreground">New Cursor sign-ins are unavailable.</p>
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
            {reconnect ? "Reconnect Cursor" : "Connect Cursor"}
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
            Disconnect Cursor
          </LoadingButton>
        ) : null}
      </div>
    </div>
  );
}
