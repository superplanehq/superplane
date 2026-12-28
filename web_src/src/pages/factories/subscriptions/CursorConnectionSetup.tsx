import { useQuery, useQueryClient } from "@tanstack/react-query";
import { organizationsListSelectableLlmModels, type MeCursorConnection } from "@/api-client";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import type { useCursorConnectionSetup } from "@/hooks/useCursorConnectionSetup";
import {
  cursorLoginUrl,
  cursorSignInErrorMessage,
  newCursorAttemptId,
  type useCursorConnection,
} from "@/hooks/useCursorConnection";
import { SUPPORT_SESSION_READ_ONLY_MESSAGE } from "@/lib/supportSession";

type SetupProps = {
  setup: ReturnType<typeof useCursorConnectionSetup>;
  organizationId: string;
  factoryId: string;
  onConnected: () => void;
  onCancel: () => void;
};

export function CursorConnectionSetupContent({ onDismiss, ...props }: SetupProps & { onDismiss: () => void }) {
  const { setup } = props;
  const close = () => {
    setup.leaveWithoutCanceling();
    onDismiss();
  };
  return (
    <>
      <CursorConnectionForm {...props} />
      {setup.retryingCancellation && setup.change.isError && (
        <div className="flex justify-end">
          <Button variant="outline" onClick={close}>
            Close without canceling
          </Button>
        </div>
      )}
    </>
  );
}

function CursorConnectionForm({ organizationId, factoryId, onConnected, onCancel, setup }: SetupProps) {
  const { currentUserId, support, query, change, refresh } = setup;
  const connection = query.data;

  if (support) return <p role="status">{SUPPORT_SESSION_READ_ONLY_MESSAGE}</p>;
  if (query.isError) {
    return (
      <div role="alert">
        SuperPlane could not load your Grok Build connection.
        <Button variant="link" onClick={() => void query.refetch()}>
          Try again
        </Button>
      </div>
    );
  }
  if (!currentUserId || query.isPending || setup.opening) return <p role="status">Loading Grok Build connection…</p>;

  if (connection?.status === "ready") {
    return (
      <CursorSetupCatalog
        key={JSON.stringify([organizationId, factoryId, currentUserId, connection.credentialRevision])}
        organizationId={organizationId}
        factoryId={factoryId}
        memberId={currentUserId}
        credentialRevision={connection.credentialRevision}
        refresh={refresh}
        startPending={change.isPending}
        onConnected={onConnected}
      />
    );
  }

  return (
    <CursorSignIn
      connection={connection}
      change={change}
      canCancelPendingAttempt={setup.canCancelPendingAttempt}
      retryingCancellation={setup.retryingCancellation}
      onCancel={onCancel}
    />
  );
}

function CursorSignIn({
  connection,
  change,
  canCancelPendingAttempt,
  retryingCancellation,
  onCancel,
}: {
  connection?: MeCursorConnection;
  change: ReturnType<typeof useCursorConnection>["change"];
  canCancelPendingAttempt: boolean;
  retryingCancellation: boolean;
  onCancel: () => void;
}) {
  const pending = connection?.status === "pending";
  const loginUrl = cursorLoginUrl(connection?.loginUrl);
  return (
    <div className="space-y-3">
      {change.isError && (
        <p role="alert">
          {cursorSignInErrorMessage(change.error, "SuperPlane could not confirm the change. Try again.")}
        </p>
      )}
      {pending && <p role="status">Sign in to Grok Build in a new tab. Then return here.</p>}
      {!connection?.available && <p role="status">New Grok Build sign-ins are unavailable.</p>}
      <div className="flex flex-wrap justify-end gap-2">
        {pending || retryingCancellation ? (
          <>
            <LoadingButton variant="outline" loading={change.isPending} onClick={onCancel}>
              {cancelActionLabel(retryingCancellation, canCancelPendingAttempt)}
            </LoadingButton>
            {/* Keep the temporary URL out of onboarding session recordings. */}
            {loginUrl && connection?.available && (
              <Button
                type="button"
                className="ph-no-capture"
                onClick={() => window.open(loginUrl, "_blank", "noopener,noreferrer")}
              >
                Open Grok Build
              </Button>
            )}
          </>
        ) : (
          <LoadingButton
            disabled={!connection?.available}
            loading={change.isPending}
            onClick={() => change.mutate({ type: "start", attemptId: newCursorAttemptId() })}
          >
            {connection?.status === "reconnect_required" ? "Reconnect Grok Build" : "Sign in to Grok Build"}
          </LoadingButton>
        )}
      </div>
    </div>
  );
}

function cancelActionLabel(retrying: boolean, canCancelPending: boolean) {
  if (retrying) return "Retry cancellation";
  return canCancelPending ? "Cancel sign-in" : "Back";
}

// Sign-in can finish before the server has saved the new member catalog.
function catalogGuidance(status?: string) {
  switch (status) {
    case "ready":
      return "No Grok Build models are available for your account in this workspace. Check the workspace model settings.";
    case "refresh_required":
      return "Refresh your models to check which ones you can use in this workspace.";
    case "retry_later":
      return "Grok Build cannot refresh your models now. Try again later.";
    default:
      return "SuperPlane could not check your Grok Build models. Check your connection and try again.";
  }
}

function CursorSetupCatalog({
  organizationId,
  factoryId,
  memberId,
  credentialRevision,
  refresh,
  startPending,
  onConnected,
}: {
  organizationId: string;
  factoryId: string;
  memberId: string;
  credentialRevision?: string;
  refresh: ReturnType<typeof useCursorConnection>["refresh"];
  startPending: boolean;
  onConnected: () => void;
}) {
  const queryClient = useQueryClient();
  const queryKey = [
    "organizations",
    organizationId,
    "selectable-llm-models",
    factoryId,
    "cursor-preview",
    memberId,
    ...(credentialRevision ? [credentialRevision] : []),
  ];
  const [initialUpdateCount] = useState(() => queryClient.getQueryState(queryKey)?.dataUpdateCount ?? 0);
  const catalog = useQuery({
    queryKey,
    queryFn: async ({ signal }) => {
      const result = await organizationsListSelectableLlmModels(
        withOrganizationHeader({
          organizationId,
          path: { id: organizationId },
          query: { factoryId, provider: "cursor", fundingSource: "subscription" },
          signal,
          throwOnError: true as const,
        }),
      );
      return result.data;
    },
    retry: 1,
    staleTime: 0,
    refetchOnMount: "always",
    refetchInterval: ({ state }) => {
      if (state.status !== "success") return false;
      // Sign-in can finish just before the server starts its initial catalog refresh.
      if (state.data?.catalogStatus === "refresh_required" && state.dataUpdateCount - initialUpdateCount < 3)
        return 2000;
      return state.data?.catalogStatus === "refreshing" ? 2000 : false;
    },
  });
  const ready =
    catalog.isSuccess &&
    !catalog.isFetching &&
    catalog.data.catalogStatus === "ready" &&
    Boolean(catalog.data.models?.length);
  const notified = useRef(false);
  useEffect(() => {
    if (!ready || startPending || notified.current) return;
    notified.current = true;
    void queryClient.invalidateQueries({ queryKey: ["factories", organizationId, factoryId, "owner-eligibility"] });
    onConnected();
  }, [ready, startPending, queryClient, organizationId, factoryId, onConnected]);

  if (catalog.isError) {
    return (
      <p role="alert">
        SuperPlane could not load your models.{" "}
        <Button variant="link" onClick={() => void catalog.refetch()}>
          Try again
        </Button>
      </p>
    );
  }
  if (ready && startPending) return <p role="status">Waiting for Grok Build sign-in to finish…</p>;
  if (catalog.isPending || catalog.data.catalogStatus === "refreshing" || ready) {
    return <p role="status">Checking Grok Build models…</p>;
  }
  return (
    <div className="space-y-3">
      <p role="status">{catalogGuidance(catalog.data.catalogStatus)}</p>
      {refresh.isError || refresh.data?.status === "retry_later" ? (
        <p role="alert">Grok Build could not refresh your models. Try again later.</p>
      ) : null}
      <LoadingButton loading={refresh.isPending} onClick={() => refresh.mutate()}>
        Refresh models
      </LoadingButton>
    </div>
  );
}
