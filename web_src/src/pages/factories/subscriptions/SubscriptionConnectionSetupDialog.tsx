import type { ComponentProps } from "react";
import type { SubscriptionProvider } from "@/lib/subscriptionAssignment";
import { ClaudeConnectionDialog } from "../claude/ClaudeConnectionDialog";
import { useClaudeConnection } from "../claude/useClaudeConnection";
import { CodexConnectionSetupDialog } from "../codex/CodexConnectionSetupDialog";

type SetupProps = ComponentProps<typeof CodexConnectionSetupDialog>;

export function SubscriptionConnectionSetupDialog({
  provider,
  ...props
}: SetupProps & { provider: SubscriptionProvider }) {
  if (provider === "claude") return <ClaudeSetup {...props} />;
  return <CodexConnectionSetupDialog {...props} />;
}

function ClaudeSetup({ organizationId, open, onOpenChange, onConnected }: SetupProps) {
  const claude = useClaudeConnection(organizationId, open);
  return <ClaudeConnectionDialog claude={claude} open={open} onOpenChange={onOpenChange} onConnected={onConnected} />;
}
