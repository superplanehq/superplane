import { useContext } from "react";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import type { AgentNoticeItem } from "./agentActivity";
import { factorySettingsSectionPath } from "../../lib/factoryPagePaths";
import { useOptionalFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { ClaudeSubscriptionAccessNotice } from "../../subscriptions/ClaudeSubscriptionAccessNotice";
import { MODEL_SOURCE_UNAVAILABLE, subscriptionName } from "@/lib/subscriptionAssignment";
import {
  ClaudeSubscriptionAccessContext,
  SubscriptionActionContext,
} from "../../subscriptions/subscriptionActionContext";
import { Button } from "@/components/ui/button";
import { Link } from "@/components/Link/link";

export function SubscriptionErrorNotice({ notice }: { notice: AgentNoticeItem }) {
  const layout = useOptionalFactoriesLayout();
  const connect = useContext(SubscriptionActionContext);
  const provider = notice.code === "claude_reconnect_required" ? "claude" : "codex";
  const access = useContext(ClaudeSubscriptionAccessContext);
  if (provider === "claude" && access.message)
    return <ClaudeSubscriptionAccessNotice message={access.message} retry={access.retry} />;
  if (provider === "claude" && !access.enabled) {
    return (
      <Alert variant="destructive" className="my-2">
        <AlertTitle>Model source unavailable</AlertTitle>
        <AlertDescription>{MODEL_SOURCE_UNAVAILABLE}</AlertDescription>
      </Alert>
    );
  }
  const reconnect = notice.code === "claude_reconnect_required" || notice.code === "chatgpt_reconnect_required";
  const accountPath = window.location.pathname.match(/^\/([^/]+)\/workspaces\/([^/]+)/);
  const connectionHref = accountPath
    ? factorySettingsSectionPath(
        accountPath[1],
        accountPath[2],
        "account",
        provider === "claude" ? "claude-code" : "codex-usage",
      )
    : undefined;
  return (
    <Alert variant="destructive" className="my-2">
      <AlertTitle>
        {notice.code === "codex_error" ? "Codex error" : `${subscriptionName[provider]} connection error`}
      </AlertTitle>
      <AlertDescription className="whitespace-pre-wrap break-words">
        {notice.text}
        {reconnect && connect && layout ? (
          <div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="mt-2"
              onClick={() => void connect(layout.organizationId, layout.factoryId, provider, "setup")}
            >
              Reconnect {subscriptionName[provider]}
            </Button>
          </div>
        ) : reconnect && connectionHref ? (
          <Link className="ml-1 underline" href={connectionHref}>
            Reconnect {subscriptionName[provider]}
          </Link>
        ) : null}
      </AlertDescription>
    </Alert>
  );
}
