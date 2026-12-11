import type { MeClaudeConnection } from "@/api-client";
import { LoadingButton } from "@/components/ui/loading-button";
import { Button } from "@/components/ui/button";
import { usePermissions } from "@/contexts/usePermissions";
import { useClaudeSubscriptionAccess } from "@/hooks/useClaudeSubscriptionAccess";
import { useState } from "react";
import { Navigate } from "react-router";
import { ClaudeConnectionDialog } from "../../claude/ClaudeConnectionDialog";
import { claudeConnectLabel, claudeStatusText } from "../../claude/claudeConnectionState";
import { useClaudeConnection, type ClaudeConnection } from "../../claude/useClaudeConnection";
import { ClaudeQuotaWindow } from "./ClaudeQuotaWindow";
import { FactorySettingsCard, FactorySettingsPageFrame } from "./FactorySettingsCard";
import { useFactorySettingsLayout } from "./factorySettingsLayoutContext";

/** A stored token, usable or rejected, can be removed. */
function claudeCanDisconnect(connection: MeClaudeConnection | undefined): boolean {
  return connection?.status === "ready" || connection?.status === "reconnect_required";
}

/** Usage only exists for a stored token, usable or rejected. */
function claudeConnected(connection: MeClaudeConnection | undefined): boolean {
  return claudeCanDisconnect(connection);
}

function ClaudeConnectionNotices({ claude, disabled }: { claude: ClaudeConnection; disabled: boolean }) {
  const connection = claude.query.data;
  const refreshingModels = claude.refreshCatalog.isPending || Boolean(connection?.activeTaskId);
  const showRefreshModels = connection?.status === "ready" && (Boolean(connection.error) || refreshingModels);
  return (
    <>
      {connection?.eligible === false ? (
        <p role="alert" className="text-xs text-muted-foreground">
          Your account cannot connect Claude in this organization.
        </p>
      ) : null}
      {connection?.error && connection.status !== "pending" ? (
        <p role="alert" className="text-xs text-muted-foreground">
          {connection.error}
        </p>
      ) : null}
      {showRefreshModels ? (
        <LoadingButton
          type="button"
          variant="outline"
          size="sm"
          disabled={disabled}
          loading={refreshingModels}
          loadingText="Refreshing models..."
          onClick={() => claude.refreshCatalog.mutate()}
        >
          Refresh models
        </LoadingButton>
      ) : null}
      {claude.query.isError ? (
        <p role="alert" className="text-xs text-muted-foreground">
          Unable to load your Claude connection. Reload the page to try again.
        </p>
      ) : null}
    </>
  );
}

function ClaudeConnectionRow({
  claude,
  disabled,
  onConnect,
}: {
  claude: ClaudeConnection;
  disabled: boolean;
  onConnect: () => void;
}) {
  const connection = claude.query.data;
  return (
    <div className="flex flex-col gap-3 rounded-md border border-border bg-muted/40 px-3 py-2 sm:flex-row sm:items-center sm:justify-between">
      <div className="min-w-0">
        <p className="break-words text-[13px] font-medium [overflow-wrap:anywhere]">
          {connection?.accountLabel || "Your Claude subscription"}
        </p>
        <p role="status" className="mt-0.5 text-xs text-muted-foreground" data-testid="claude-connection-status">
          {claudeStatusText(claude.query.isLoading, connection)}
        </p>
      </div>
      <div className="flex flex-wrap gap-2">
        <LoadingButton
          type="button"
          variant="outline"
          size="sm"
          disabled={disabled}
          loading={claude.start.isPending}
          onClick={onConnect}
        >
          {claudeConnectLabel(connection)}
        </LoadingButton>
        {claudeCanDisconnect(connection) ? (
          <LoadingButton
            type="button"
            variant="outline"
            size="sm"
            disabled={disabled}
            loading={claude.disconnect.isPending}
            onClick={() => claude.disconnect.mutate()}
          >
            Disconnect Claude
          </LoadingButton>
        ) : null}
      </div>
    </div>
  );
}

function ClaudeUsageCard({ connection }: { connection: MeClaudeConnection }) {
  const windows = connection.usage ?? [];
  return (
    <FactorySettingsCard
      title={connection.accountLabel || "Claude subscription"}
      description={
        connection.usageObservedAt ? `Last updated ${new Date(connection.usageObservedAt).toLocaleString()}` : undefined
      }
    >
      <div className="space-y-4 text-[13px]">
        {connection.status === "reconnect_required" ? (
          <p>Reconnect your Claude subscription to run tasks again.</p>
        ) : null}
        {windows.length > 0 ? (
          windows.map((window) => <ClaudeQuotaWindow key={window.id} window={window} />)
        ) : (
          <p>No usage reported yet.</p>
        )}
        <p className="text-[12px] text-muted-foreground">
          Usage updates when Claude Code reports subscription limits during a run.
        </p>
      </div>
    </FactorySettingsCard>
  );
}

export function ClaudeAccountRoute() {
  const { organizationId } = useFactorySettingsLayout();
  const access = useClaudeSubscriptionAccess(organizationId);
  if (access.enabled === false) return <Navigate to={`/${organizationId}`} replace />;
  if (!access.enabled) {
    return (
      <FactorySettingsPageFrame title="Claude Code">
        <p role="status">{access.message}</p>
        {access.retry && <Button onClick={access.retry}>Try again</Button>}
      </FactorySettingsPageFrame>
    );
  }
  return <FactorySettingsAccountClaudePage />;
}

export function FactorySettingsAccountClaudePage() {
  const { organizationId } = useFactorySettingsLayout();
  const { isLoading } = usePermissions();
  const claude = useClaudeConnection(organizationId);
  const [open, setOpen] = useState(false);
  const disabled =
    isLoading ||
    claude.query.isLoading ||
    claude.query.data?.eligible === false ||
    claude.start.isPending ||
    claude.disconnect.isPending ||
    claude.refreshCatalog.isPending;

  return (
    <FactorySettingsPageFrame title="Claude Code">
      <FactorySettingsCard
        title="Your Claude Code connection"
        description="Connect once to use Claude Code across this organization’s workspaces."
      >
        <div className="space-y-2">
          <ClaudeConnectionRow
            claude={claude}
            disabled={disabled}
            onConnect={() => {
              if (claude.query.data?.status === "ready") {
                claude.start.mutate(undefined, { onSuccess: () => setOpen(true) });
              } else {
                setOpen(true);
              }
            }}
          />
          <ClaudeConnectionNotices claude={claude} disabled={disabled} />
          <p className="text-xs text-muted-foreground">
            Claude Code nodes that use a subscription run with the task owner’s connection.
          </p>
        </div>
      </FactorySettingsCard>
      {claude.query.isPending ? <p role="status">Loading Claude usage…</p> : null}
      {claudeConnected(claude.query.data) && claude.query.data ? (
        <ClaudeUsageCard connection={claude.query.data} />
      ) : null}
      <ClaudeConnectionDialog claude={claude} open={open} onOpenChange={setOpen} />
    </FactorySettingsPageFrame>
  );
}
